package app

// Region stats platform: the worker
// periodically reads each hub region's WHOLE order book and stores
// per-type statistics -- best and typical (median) prices and the
// 9-in-10 bands on both sides, order counts, remaining volumes --
// in market_region_stats (schema 031). Everything later market
// phases read starts here, and pages only ever SELECT these rows;
// aggregation happens at sweep time, never at render time.
//
// That row is the stat pack (schema 101): the full order-book
// statistics set per side (summarizeSide) and the trend figures
// derived from the daily copy (RefreshMarketStatPackTrends) ride
// on it, so the scanner, item pages, baskets, the LP store,
// alerts and trade ideas all read one canonical row per
// (region, type) instead of deriving their own.
//
// The sweep (market_region_sweep.go) reads a region's whole book
// inside one of ESI's cache windows on its own lane, and the store
// below writes only the items whose orders changed since the
// region's held book (market_hub_book.go), in one transaction, so
// readers never see a half-written region. The first sweep after a
// restart, and the first of each UTC day, writes every item. A
// region re-sweeps once its data is regionSweepGate old (tracked in
// market_fetch_state under sweep_<region_id>, the same fetched-state
// bookkeeping the other market passes use).

import (
	"context"
	"errors"
	"fmt"
	"sort"
	"strconv"
	"sync"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"

	db "evesynapse/internal/db/sqlc"
	"evesynapse/internal/logging"
	"evesynapse/internal/markethistory"
	"evesynapse/internal/pricing"
)

const sweepBatchSize = 2000

const (
	// regionSweepGate is how stale a region's stored stats may
	// get before the lane sweeps that region again: one of ESI's
	// five-minute windows on the market order route, so each hub
	// is read once per copy ESI publishes and never twice.
	regionSweepGate = 5 * time.Minute
	// maxRegionSweepPagesTotal is a safety stop far beyond any
	// real book: if a region ever reported more pages than
	// this, the sweep reads only this many.
	maxRegionSweepPagesTotal = 2000
)

// regionSweepKind names a region's sweep row in
// market_fetch_state.
func regionSweepKind(regionID int64) string {
	return fmt.Sprintf("sweep_%d", regionID)
}

// sweptRegions is the fixed set of regions the region-stats
// sweep covers: the five hub regions, plus ESI's global
// market region (globalMarketRegion), whose book no hub
// region carries -- PLEX trades there, essentially alone.
// A permanent fixture of the worker, never heat- or
// presence-driven: the global book is one type deep, so
// sweeping it costs a page or two per cycle. It is NOT part
// of marketRegions: the global market is not a hub a page
// offers as a place, only a book the sweep reads.
var sweptRegions = func() []marketRegionOption {
	out := make([]marketRegionOption, 0, len(marketRegions)+1)
	out = append(out, marketRegions...)
	out = append(out, marketRegionOption{ID: globalMarketRegion, Name: "Global PLEX market"})
	return out
}()

// stationKey identifies one (place, type) pair during a sweep.
type stationKey struct {
	LocationID int64
	TypeID     int64
}

// stationAccum gathers one place-and-type's book during a sweep:
// the best and typical (median) prices on each side, the order
// counts, and the remaining volumes. The bests, counts and
// volumes come from the staged book's SQL aggregates; the
// typicals are distilled from the per-type price lists the
// region pass already walks (see storeRegionSweepState), so no
// second pass over the book is needed.
type stationAccum struct {
	BestSell    float64 // lowest sell price seen; 0 = none yet
	BestBuy     float64 // highest buy price seen; 0 = none yet
	TypicalSell float64 // typical sell price (trimSide); 0 = no sell orders
	TypicalBuy  float64 // typical buy price (trimSide); 0 = no buy orders
	SellOrders  int64
	BuyOrders   int64
	SellVolume  int64
	BuyVolume   int64
}

// sweepPageWindow is how many of one region's book pages are read
// at once. Six regions sweep side by side, so a busy cycle has a few
// dozen requests in flight; ESI's rate budgets, seen coming in the
// client (esi/ratelimit.go), still refuse any that would overdraw.
const sweepPageWindow = 6

const (
	// sweepBackoffBase is a region's wait after its first failed
	// page; consecutive failures double it up to sweepBackoffMax.
	sweepBackoffBase = 5 * time.Minute
	sweepBackoffMax  = 30 * time.Minute
)

// sweepRegionPace is one region's in-memory pacing state: its
// failure backoff and its current page window. It lives on the
// Application (sweepPace) in memory only, by design for this
// hotfix: a restart forgets it and grants each region one fresh
// attempt, which is harmless (the staged cursor on disk is what
// protects progress).
type sweepRegionPace struct {
	failures    int       // consecutive failed pages since the last success
	nextAttempt time.Time // no fetch before this while failures > 0
	window      int       // current page window; 0 means sweepPageWindow
}

// sweepBackoffDelay is the wait after failures consecutive failed
// pages: sweepBackoffBase, doubling, capped at sweepBackoffMax.
func sweepBackoffDelay(failures int) time.Duration {
	delay := sweepBackoffBase
	for i := 1; i < failures && delay < sweepBackoffMax; i++ {
		delay *= 2
	}
	if delay > sweepBackoffMax {
		delay = sweepBackoffMax
	}
	return delay
}

// sweepPaceOf returns the region's pace, creating it on first use.
// The caller must hold sweepPaceMu.
func (app *Application) sweepPaceOf(regionID int64) *sweepRegionPace {
	if app.sweepPace == nil {
		app.sweepPace = make(map[int64]*sweepRegionPace)
	}
	pace, ok := app.sweepPace[regionID]
	if !ok {
		pace = &sweepRegionPace{}
		app.sweepPace[regionID] = pace
	}
	return pace
}

// sweepBackedOff reports whether the region is still waiting out
// the backoff from its last failed page at now.
func (app *Application) sweepBackedOff(regionID int64, now time.Time) bool {
	app.sweepPaceMu.Lock()
	defer app.sweepPaceMu.Unlock()
	pace := app.sweepPace[regionID]
	return pace != nil && now.Before(pace.nextAttempt)
}

// noteSweepPageFailure records a failed page for the region: the
// consecutive-failure count grows, the next attempt waits out the
// backoff, and the page window drops to one page until a full
// window lands clean. It returns the wait now in force. ESI
// error-limit stops never reach here; those stay global.
func (app *Application) noteSweepPageFailure(regionID int64, now time.Time) time.Duration {
	app.sweepPaceMu.Lock()
	defer app.sweepPaceMu.Unlock()
	pace := app.sweepPaceOf(regionID)
	pace.failures++
	pace.window = 1
	delay := sweepBackoffDelay(pace.failures)
	pace.nextAttempt = now.Add(delay)
	return delay
}

// holdSweep keeps the region from starting a read before until,
// without counting a failure or narrowing its page window.
func (app *Application) holdSweep(regionID int64, until time.Time) {
	app.sweepPaceMu.Lock()
	defer app.sweepPaceMu.Unlock()
	app.sweepPaceOf(regionID).nextAttempt = until
}

// noteSweepPageSuccess records a landed page for the region: any
// failure backoff resets, so a route that recovers sweeps at full
// pace again.
func (app *Application) noteSweepPageSuccess(regionID int64) {
	app.sweepPaceMu.Lock()
	defer app.sweepPaceMu.Unlock()
	if pace := app.sweepPace[regionID]; pace != nil {
		pace.failures = 0
		pace.nextAttempt = time.Time{}
	}
}

// sweepWindow is the region's current page window: the full
// sweepPageWindow, or the reduced one a failed page left it on.
func (app *Application) sweepWindow(regionID int64) int {
	app.sweepPaceMu.Lock()
	defer app.sweepPaceMu.Unlock()
	if pace := app.sweepPace[regionID]; pace != nil && pace.window > 0 {
		return pace.window
	}
	return sweepPageWindow
}

// noteSweepWindowClean records a window that landed every page: a
// region on a reduced window steps one page back toward the full
// window.
func (app *Application) noteSweepWindowClean(regionID int64) {
	app.sweepPaceMu.Lock()
	defer app.sweepPaceMu.Unlock()
	if pace := app.sweepPace[regionID]; pace != nil && pace.window > 0 && pace.window < sweepPageWindow {
		pace.window++
	}
}

// marketRegionLabel names a region for logs; hub IDs resolve to
// their marketRegions name, anything else is just the ID.
func marketRegionLabel(regionID int64) string {
	if name, ok := marketStaticRegionName(regionID); ok {
		return name
	}
	return strconv.FormatInt(regionID, 10)
}

// regionLogLabel names a region for logs like marketRegionLabel,
// naming any other region from the in-memory SDE when it can.
func (app *Application) regionLogLabel(regionID int64) string {
	if name, ok := marketStaticRegionName(regionID); ok {
		return name
	}
	if name, ok := aggregateName(regionID); ok {
		return name
	}
	if name, ok := app.sdeRegion(regionID); ok && name != "" {
		return name
	}
	return strconv.FormatInt(regionID, 10)
}

// regionStoreResult is what one stored sweep wrote: whether it was a
// full write, the items written and the items removed, and how many
// station rows it wrote.
type regionStoreResult struct {
	sweptAt     time.Time // when the stored sweep fetched the region's book; zero if it did not store
	full        bool
	written     int
	stationRows int
	changed     []int64
	gone        []int64
	itemPrices  []pricing.ItemPrice
}

// regionTypeStats is one item's region figures from its book.
type regionTypeStats struct {
	sell, buy             sideStats
	sellVolume, buyVolume int64
	// sellExpect and buyExpect are the range (low, high) each side's
	// anchor source expects, for the far-price warning; 0, 0 when
	// unknown or the side is empty.
	sellExpect, buyExpect [2]float64
}

// bookRow is one stored-book row: the top orders per side the sweep
// keeps for the Market page (schema 050), in display order (sells
// price-ascending, buys price-descending).
type bookRow struct {
	isBuy                int64
	rank                 int64
	price                float64
	volumeRemain         int64
	minVolume            int64
	locationID, systemID int64
	orderRange           string
}

// bookOrderKey is one stored top-order row's place: item, side, rank.
type bookOrderKey struct{ typeID, isBuy, rank int64 }

// bookDiffChunk is how many items one stored-book comparison reads at
// a time, so a full rewrite never holds a region's whole stored book.
const bookDiffChunk = 2000

// writeBookOrderDiff stores a region's top orders (market_book_orders)
// writing only what differs from the stored rows: a row whose order
// changed is upserted, a rank the book no longer fills and an item no
// longer in the book are deleted, and an unchanged row is left as it
// is. Readers date unchanged rows by the region's sweep stamp. (The
// table was rewritten wholesale per changed item, about 806k rows an
// hour on prod; Nate 2026-12-02: write only what changed.)
func writeBookOrderDiff(ctx context.Context, tx pgx.Tx, regionID int64, full bool, changed, gone []int64, bookByType map[int64][]bookRow, now time.Time) (upserted, deleted int64, err error) {
	for start := 0; start < len(changed); start += bookDiffChunk {
		chunk := changed[start:min(start+bookDiffChunk, len(changed))]
		stored := make(map[bookOrderKey]bookRow)
		rows, err := tx.Query(ctx, `
			SELECT type_id, is_buy_order, rank, price, volume_remain, min_volume, location_id, system_id, order_range
			FROM market_book_orders
			WHERE region_id = $1 AND type_id = ANY($2::bigint[])
		`, regionID, chunk)
		if err != nil {
			return upserted, deleted, err
		}
		for rows.Next() {
			var typeID int64
			var br bookRow
			if err := rows.Scan(&typeID, &br.isBuy, &br.rank, &br.price, &br.volumeRemain, &br.minVolume, &br.locationID, &br.systemID, &br.orderRange); err != nil {
				rows.Close()
				return upserted, deleted, err
			}
			stored[bookOrderKey{typeID, br.isBuy, br.rank}] = br
		}
		rows.Close()
		if err := rows.Err(); err != nil {
			return upserted, deleted, err
		}

		var put []bookOrderKey
		putRow := make(map[bookOrderKey]bookRow)
		for _, typeID := range chunk {
			for _, br := range bookByType[typeID] {
				k := bookOrderKey{typeID, br.isBuy, br.rank}
				if old, ok := stored[k]; ok && old == br {
					delete(stored, k) // unchanged: left as it is
					continue
				}
				delete(stored, k)
				put = append(put, k)
				putRow[k] = br
			}
		}
		// What is left in stored is no longer in the book.
		drop := make([]bookOrderKey, 0, len(stored))
		for k := range stored {
			drop = append(drop, k)
		}

		for s := 0; s < len(put); s += sweepBatchSize {
			part := put[s:min(s+sweepBatchSize, len(put))]
			n := len(part)
			tIDs, isBuys, ranks := make([]int64, n), make([]int64, n), make([]int64, n)
			prices, vols, minVols := make([]float64, n), make([]int64, n), make([]int64, n)
			locIDs, sysIDs, ranges := make([]int64, n), make([]int64, n), make([]string, n)
			for i, k := range part {
				br := putRow[k]
				tIDs[i], isBuys[i], ranks[i] = k.typeID, k.isBuy, k.rank
				prices[i], vols[i], minVols[i] = br.price, br.volumeRemain, br.minVolume
				locIDs[i], sysIDs[i], ranges[i] = br.locationID, br.systemID, br.orderRange
			}
			if _, err := tx.Exec(ctx, `
				INSERT INTO market_book_orders (region_id, type_id, is_buy_order, rank, price, volume_remain, min_volume, location_id, system_id, order_range, updated_at)
				SELECT $1, unnest($2::bigint[]), unnest($3::bigint[]), unnest($4::bigint[]), unnest($5::float8[]), unnest($6::bigint[]), unnest($7::bigint[]), unnest($8::bigint[]), unnest($9::bigint[]), unnest($10::text[]), $11
				ON CONFLICT (region_id, type_id, is_buy_order, rank) DO UPDATE SET
					price = excluded.price, volume_remain = excluded.volume_remain,
					min_volume = excluded.min_volume, location_id = excluded.location_id,
					system_id = excluded.system_id, order_range = excluded.order_range,
					updated_at = excluded.updated_at
			`, regionID, tIDs, isBuys, ranks, prices, vols, minVols, locIDs, sysIDs, ranges, now); err != nil {
				return upserted, deleted, err
			}
			upserted += int64(n)
		}
		for s := 0; s < len(drop); s += sweepBatchSize {
			part := drop[s:min(s+sweepBatchSize, len(drop))]
			n := len(part)
			tIDs, isBuys, ranks := make([]int64, n), make([]int64, n), make([]int64, n)
			for i, k := range part {
				tIDs[i], isBuys[i], ranks[i] = k.typeID, k.isBuy, k.rank
			}
			tag, err := tx.Exec(ctx, `
				DELETE FROM market_book_orders m
				USING unnest($2::bigint[], $3::bigint[], $4::bigint[]) AS d(type_id, is_buy_order, rank)
				WHERE m.region_id = $1 AND m.type_id = d.type_id AND m.is_buy_order = d.is_buy_order AND m.rank = d.rank
			`, regionID, tIDs, isBuys, ranks)
			if err != nil {
				return upserted, deleted, err
			}
			deleted += tag.RowsAffected()
		}
	}
	// Items no longer in the book. A full write names every item the
	// book holds; anything else stored for the region is gone.
	var tag pgconn.CommandTag
	switch {
	case full:
		tag, err = tx.Exec(ctx, `DELETE FROM market_book_orders WHERE region_id = $1 AND NOT (type_id = ANY($2::bigint[]))`, regionID, changed)
	case len(gone) > 0:
		tag, err = tx.Exec(ctx, `DELETE FROM market_book_orders WHERE region_id = $1 AND type_id = ANY($2::bigint[])`, regionID, gone)
	}
	if err != nil {
		return upserted, deleted, err
	}
	deleted += tag.RowsAffected()
	return upserted, deleted, nil
}

// typeFigures distills one item's book into its region figures and
// its top orders, each side's typical trimmed around its anchor.
// Margin-scam buy orders (min_volume > qBuyTarget) are filtered out of
// stored buy book rows so LOW_RAM_MODE walks match full-RAM walks.
func typeFigures(tb *typeBook, a typeAnchors, qBuyTarget int64) (regionTypeStats, []bookRow) {
	var st regionTypeStats
	sellPrices := make([]float64, len(tb.sells))
	for i, o := range tb.sells {
		sellPrices[i] = o.Price
		st.sellVolume += o.VolumeRemain
	}
	buyPrices := make([]float64, len(tb.buys))
	for i, o := range tb.buys {
		buyPrices[i] = o.Price
		st.buyVolume += o.VolumeRemain
	}
	st.sell = summarizeSide(sellPrices, false, a.sell.price)
	st.buy = summarizeSide(buyPrices, true, a.buy.price)
	st.sellExpect = sideExpect(st.sell, a.sell)
	st.buyExpect = sideExpect(st.buy, a.buy)
	var top []bookRow
	for i := 0; i < len(tb.sells) && i < storedBookDepth; i++ {
		o := tb.sells[i]
		minVol := o.MinVolume
		if minVol <= 0 {
			minVol = 1
		}
		top = append(top, bookRow{isBuy: 0, rank: int64(i), price: o.Price, volumeRemain: o.VolumeRemain, minVolume: minVol, locationID: o.LocationID, systemID: o.SystemID, orderRange: orderRanges[o.Range]})
	}
	buyRank := int64(0)
	for i := 0; i < len(tb.buys) && buyRank < storedBookDepth; i++ {
		o := tb.buys[len(tb.buys)-1-i]
		minVol := o.MinVolume
		if minVol <= 0 {
			minVol = 1
		}
		po := pricing.Order{Price: o.Price, VolumeRemain: o.VolumeRemain, MinVolume: minVol, IsBuy: true}
		if !pricing.IsValidBuyOrder(po, qBuyTarget) {
			continue
		}
		top = append(top, bookRow{isBuy: 1, rank: buyRank, price: o.Price, volumeRemain: o.VolumeRemain, minVolume: minVol, locationID: o.LocationID, systemID: o.SystemID, orderRange: orderRanges[o.Range]})
		buyRank++
	}
	return st, top
}

// sideExpect is the range a side's anchor source expects: the
// anchor's own, or, for a side anchored on its own orders, its own
// trimmed 9-in-10 band.
func sideExpect(s sideStats, a sideAnchor) [2]float64 {
	switch {
	case s.Orders == 0:
		return [2]float64{}
	case a.price > 0:
		return a.expect
	}
	return [2]float64{s.Trim.Low90, s.Trim.High90}
}

// typeAnchors are one item's typical anchors in a region.
type typeAnchors struct {
	sell, buy sideAnchor
}

// sideAnchor is one side's anchor (0: the side anchors on its own
// orders) and the range (low, high) its source expects: the 30-day
// P10 to P90 of daily average traded prices for a traded anchor, the
// Universe book's trimmed 9-in-10 band for a value anchor; 0, 0
// when unknown.
type sideAnchor struct {
	price  float64
	expect [2]float64
}

// typicalAnchors reads the anchors (bookAnchor) of the items a
// region's sweep writes, in batch reads made before the write replaces
// the rows: the region's own stats rows, the engine's estimated values
// at The Forge, and the Universe region's rows (for the expected band
// around a value anchor), as stored at their last sweeps.
func (app *Application) typicalAnchors(ctx context.Context, regionID int64, typeIDs []int64, now time.Time) (map[int64]typeAnchors, error) {
	out := make(map[int64]typeAnchors, len(typeIDs))
	if len(typeIDs) == 0 {
		return out, nil
	}
	own, err := app.anchorFiguresFor(ctx, regionID, typeIDs)
	if err != nil {
		return nil, err
	}
	universe := map[int64]anchorFigures{}
	values := map[int64]float64{}
	var universeBook *hubBook
	if regionID != marketUniverseRegion {
		if universe, err = app.anchorFiguresFor(ctx, marketUniverseRegion, typeIDs); err != nil {
			return nil, err
		}
		universeBook = app.heldHubBook(marketUniverseRegion)
		values = app.valueAnchors(ctx, typeIDs)
	}
	today := histToday(now)
	for _, typeID := range typeIDs {
		price, source := bookAnchor(regionID, own[typeID], anchorFigures{value: values[typeID]})
		var a typeAnchors
		for _, buy := range []bool{false, true} {
			side := sideAnchor{price: price}
			switch source {
			case anchorTraded:
				if app.historyMemOn() {
					side.expect = tradedBand30d(app.histMem.get(marketKey{RegionID: regionID, TypeID: typeID}), today)
				}
			case anchorValue:
				side.expect = universeBand(universeBook, typeID, universe[typeID], buy)
			}
			if buy {
				a.buy = side
			} else {
				a.sell = side
			}
		}
		out[typeID] = a
	}
	return out, nil
}

// anchorFiguresFor reads the anchor figures of a region's stored rows
// for a set of types in one read; a type with no row is absent.
func (app *Application) anchorFiguresFor(ctx context.Context, regionID int64, typeIDs []int64) (map[int64]anchorFigures, error) {
	rows, err := app.queries.ListMarketAnchorFigures(ctx, db.ListMarketAnchorFiguresParams{RegionID: regionID, TypeIds: typeIDs})
	if err != nil {
		return nil, err
	}
	out := make(map[int64]anchorFigures, len(rows))
	for _, r := range rows {
		out[r.TypeID] = anchorFigures{iskTraded7d: r.IskTraded7d, avgOrders7d: r.AvgOrders7d, avgVol7d: r.AvgVol7d}
	}
	return out, nil
}

// universeBand is the held Universe book's trimmed 9-in-10 band for
// one side of an item, around the Universe's own anchor; 0, 0 without
// a held Universe book (low-RAM mode, or before its first build).
func universeBand(book *hubBook, typeID int64, universe anchorFigures, buy bool) [2]float64 {
	if book == nil || book.types[typeID] == nil {
		return [2]float64{}
	}
	side := book.types[typeID].sells
	if buy {
		side = book.types[typeID].buys
	}
	n := len(side)
	if n == 0 {
		return [2]float64{}
	}
	// The held sides are price-ascending; buys read best first from
	// the end.
	at := func(i int) float64 { return side[i].Price }
	if buy {
		at = func(i int) float64 { return side[n-1-i].Price }
	}
	anchor, _ := bookAnchor(marketUniverseRegion, universe, anchorFigures{})
	t := trimSorted(len(side), at, anchor)
	return [2]float64{t.Low90, t.High90}
}

// typeStations distills one item's book per place: bests, counts,
// volumes and the typical price on each side, over orders with a known
// place. Each place's typical is trimmed around the region side's
// anchor (sideTrim.Anchor), so a station and its region use one rule.
// A buy order whose min_volume exceeds the fill target (fill) counts in
// the place's orders and volume but is never its best buy: the engine's
// margin-scam rule (pricing.IsValidBuyOrder), so the scanner and the
// item page read one best buy.
func typeStations(tb *typeBook, sellAnchor, buyAnchor float64, fill int64) map[int64]*stationAccum {
	out := make(map[int64]*stationAccum)
	sells := make(map[int64][]float64)
	buys := make(map[int64][]float64)
	for _, o := range tb.sells {
		if o.LocationID <= 0 {
			continue
		}
		acc := out[o.LocationID]
		if acc == nil {
			acc = &stationAccum{}
			out[o.LocationID] = acc
		}
		if acc.SellOrders == 0 || o.Price < acc.BestSell {
			acc.BestSell = o.Price
		}
		acc.SellOrders++
		acc.SellVolume += o.VolumeRemain
		sells[o.LocationID] = append(sells[o.LocationID], o.Price)
	}
	for _, o := range tb.buys {
		if o.LocationID <= 0 {
			continue
		}
		acc := out[o.LocationID]
		if acc == nil {
			acc = &stationAccum{}
			out[o.LocationID] = acc
		}
		minVol := o.MinVolume
		if minVol <= 0 {
			minVol = 1
		}
		if o.Price > acc.BestBuy && pricing.IsValidBuyOrder(pricing.Order{Price: o.Price, VolumeRemain: o.VolumeRemain, MinVolume: minVol}, fill) {
			acc.BestBuy = o.Price
		}
		acc.BuyOrders++
		acc.BuyVolume += o.VolumeRemain
		buys[o.LocationID] = append(buys[o.LocationID], o.Price)
	}
	// The book's sides are held price-ascending: a place's sells are
	// best first as gathered, its buys best first read from the end.
	for loc, p := range sells {
		out[loc].TypicalSell = trimSide(p, sellAnchor).Median
	}
	for loc, p := range buys {
		out[loc].TypicalBuy = trimSorted(len(p), func(i int) float64 { return p[len(p)-1-i] }, buyAnchor).Median
	}
	return out
}

// regionStatRow is a generated row of the stats readers that join the
// region sweep stamp (schema 198). Each has exactly the fields of
// db.MarketRegionStat; its swept_at is the later of the row's own
// stamp and its region's.
type regionStatRow interface {
	db.GetMarketRegionStatRow | db.ListMarketRegionStatsByTypeRow | db.ListMarketRegionStatsByRegionRow |
		db.ListMarketRegionStatsForTypesRow | db.ListStatPackRegionStatsRow
}

// regionStats converts a stats reader's rows to db.MarketRegionStat
// and passes its error through, so a call reads
// regionStats(q.ListMarketRegionStatsByType(ctx, typeID)).
func regionStats[T regionStatRow](rows []T, err error) ([]db.MarketRegionStat, error) {
	if err != nil {
		return nil, err
	}
	out := make([]db.MarketRegionStat, len(rows))
	for i := range rows {
		out[i] = db.MarketRegionStat(rows[i])
	}
	return out, nil
}

// storeRegionBook writes a swept book into the stored stats. With
// the region's previous book (ob) in hand and the same UTC day, it
// writes only the items whose orders or stored sold-per-day figure
// changed and removes the items that left the book; otherwise it
// rewrites the region whole. Every derived set the sweep feeds
// (daily rows, trends, price lines, change feed, LP values, basket
// values, station rows and heat, the stored top orders, the station
// leaderboard) is written in the same transaction, so a reader never
// sees one figure beside another from a different sweep. Per-item
// figures reuse summarizeSide over the book's own prices -- the exact
// median / 9-in-10 math the item page quotes.
// pointTrendSeedKind prefixes the fetch-state record of a region's one
// full rewrite after schema 200: the 7-day changes became point
// changes and the stats rows gained traded averages, so every item of
// the region is rewritten once (trends, traded figures, ranked movers,
// in the sweep's own transaction) rather than only the items whose
// book moved. Absent, the region's next store is a full write.
const pointTrendSeedKind = "point_trend_seed"

// typicalTrimSeedKind prefixes the record of a region's one full
// rewrite after schema 204: every typical became the trimmed median
// (trimSide) and the rows gained far flags and expected ranges.
const typicalTrimSeedKind = "typical_trim_seed"

// pricingSeedKind prefixes the record of a region's one full rewrite
// so market_item_prices populates every active type: v1 after schema
// 205, v2 after schema 213 so every row gains its executable prices.
const pricingSeedKind = "unified_pricing_seed_v2"

// pricingAnchorRewriteKind prefixes the record of a region's one full
// rewrite after the Layer 2 anchor seed, so every item's ItemPrice is
// recomputed with its anchor (the first rewrite can run before the seed).
const pricingAnchorRewriteKind = "unified_pricing_anchor_rewrite_v1"

// valueMovesSeedKind prefixes the record of a region's one full rewrite
// after schemas 214 and 215 and the value daily backfill, so
// market_value_moves holds every priced type's value moves before Trends,
// the watchlist and its alerts read them.
const valueMovesSeedKind = "value_moves_seed_v1"

// anchorsSeeded reports whether the one-time Layer 2 anchor seed has
// run, remembered once seen.
func (app *Application) anchorsSeeded(ctx context.Context) bool {
	app.regionSeededMu.Lock()
	done := app.regionSeeded[pricingAnchorsSeedKind]
	app.regionSeededMu.Unlock()
	if done {
		return true
	}
	if _, err := app.queries.GetMarketFetchState(ctx, pricingAnchorsSeedKind); err != nil {
		return false
	}
	app.noteRegionSeeded(pricingAnchorsSeedKind)
	return true
}

// regionSeedDue reports whether a region still needs the one full
// rewrite a seed kind marks. A region found done is kept in memory, so
// the table is asked once per region and kind per process. A failed
// read is not a reason to rewrite.
func (app *Application) regionSeedDue(ctx context.Context, kind string, regionID int64) bool {
	key := kind + "_" + strconv.FormatInt(regionID, 10)
	app.regionSeededMu.Lock()
	done := app.regionSeeded[key]
	app.regionSeededMu.Unlock()
	if done {
		return false
	}
	_, err := app.queries.GetMarketFetchState(ctx, key)
	switch {
	case err == nil:
		app.noteRegionSeeded(key)
		return false
	case errors.Is(err, pgx.ErrNoRows):
		return true
	default:
		logging.Errorf("worker: %s state for %s: %v", kind, marketRegionLabel(regionID), err)
		return false
	}
}

// markRegionSeeded records a region's full rewrite for a seed kind as
// done.
func (app *Application) markRegionSeeded(ctx context.Context, kind string, regionID int64) {
	key := kind + "_" + strconv.FormatInt(regionID, 10)
	app.recordMarketFetch(ctx, key, fetchStateOK, "")
	app.noteRegionSeeded(key)
}

func (app *Application) noteRegionSeeded(key string) {
	app.regionSeededMu.Lock()
	defer app.regionSeededMu.Unlock()
	if app.regionSeeded == nil {
		app.regionSeeded = make(map[string]bool)
	}
	app.regionSeeded[key] = true
}

func (app *Application) storeRegionBook(ctx context.Context, regionID int64, nb, ob *hubBook) (regionStoreResult, error) {
	var res regionStoreResult
	now := time.Now().UTC()
	day := now.Format("2006-01-02")
	nb.sweptAt, nb.day = now, day
	// A made-up region (Universe, Trade hubs: market_aggregate.go) is
	// a merged book of real regions' orders: it stores the region
	// figures and daily rows, never top orders (its book is held in
	// memory only), station rows, heat or leaderboard rows, which
	// belong to the real regions.
	aggregate := isMadeUpMarketRegion(regionID)

	// Sold per day per type, the 7-day average the scanner and
	// tradefinder read. History ingest keeps it current on the
	// region's stats rows (RefreshMarketRegionStatAvgVolume), so the
	// sweep reads those; only types the region's book has just
	// gained are computed here, by key. Types with no recorded
	// history store 0.
	avgRows, err := app.queries.ListMarketRegionAvgVolumes(ctx, regionID)
	if err != nil {
		return res, err
	}
	nb.avgVolume = make(map[int64]float64, len(nb.types))
	for _, row := range avgRows {
		nb.avgVolume[row.TypeID] = row.AvgDailyVolume
	}
	var gained []int64
	for typeID := range nb.types {
		if _, ok := nb.avgVolume[typeID]; !ok {
			gained = append(gained, typeID)
		}
	}
	if len(gained) > 0 && app.historyMemOn() {
		for typeID, v := range app.histMem.avgDailyVolumes(regionID, gained) {
			nb.avgVolume[typeID] = v
		}
	} else if len(gained) > 0 {
		newRows, err := app.queries.ListMarketAvgDailyVolumesForTypes(ctx, db.ListMarketAvgDailyVolumesForTypesParams{RegionID: regionID, TypeIds: gained})
		if err != nil {
			return res, err
		}
		for _, row := range newRows {
			nb.avgVolume[row.TypeID] = row.AvgDailyVolume
		}
	}

	pointSeed := app.regionSeedDue(ctx, pointTrendSeedKind, regionID)
	trimSeed := app.regionSeedDue(ctx, typicalTrimSeedKind, regionID)
	pricingSeed := app.regionSeedDue(ctx, pricingSeedKind, regionID)
	anchorRewrite := app.anchorsSeeded(ctx) && app.regionSeedDue(ctx, pricingAnchorRewriteKind, regionID)
	valueMovesSeed := app.valueDailyBackfilled(ctx) && app.regionSeedDue(ctx, valueMovesSeedKind, regionID)
	anchorDirty := app.anchorStore.takeDirty(regionID)
	anchorDirtySet := make(map[int64]bool, len(anchorDirty))
	for _, t := range anchorDirty {
		anchorDirtySet[t] = true
	}
	res.full = ob == nil || ob.day != day || pointSeed || trimSeed || pricingSeed || anchorRewrite || valueMovesSeed
	if res.full {
		for typeID := range nb.types {
			res.changed = append(res.changed, typeID)
		}
	} else {
		for typeID, tb := range nb.types {
			if !sameTypeBook(ob.types[typeID], tb) || ob.avgVolume[typeID] != nb.avgVolume[typeID] || anchorDirtySet[typeID] {
				res.changed = append(res.changed, typeID)
			}
		}
		for typeID := range ob.types {
			if nb.types[typeID] == nil {
				res.gone = append(res.gone, typeID)
			}
		}
	}
	sort.Slice(res.changed, func(i, j int) bool { return res.changed[i] < res.changed[j] })
	sort.Slice(res.gone, func(i, j int) bool { return res.gone[i] < res.gone[j] })
	res.written = len(res.changed)
	if !res.full && len(res.changed) == 0 && len(res.gone) == 0 {
		// Nothing moved, so no stats rewrite: the sweep still
		// verified every type in the region's book, and the region
		// stamp records that (schema 198).
		if err := app.queries.UpsertMarketRegionSweep(ctx, db.UpsertMarketRegionSweepParams{RegionID: regionID, SweptAt: now}); err != nil {
			return res, err
		}
		app.noteRegionVerified(regionID, now)
		res.sweptAt = now
		app.recordMarketFetch(ctx, regionSweepKind(regionID), fetchStateOK, "")
		return res, nil
	}
	touched := append(append([]int64(nil), res.changed...), res.gone...)

	// Load Layer 2 HistoryAnchors (O(1) RAM map in normal mode, single
	// region-scoped SELECT in LOW_RAM_MODE=1).
	regionAnchors, err := app.loadRegionAnchors(ctx, regionID)
	if err != nil {
		return res, fmt.Errorf("history anchors: %w", err)
	}
	var forgeAnchors map[int64]pricing.HistoryAnchor
	if regionID != defaultMarketRegion && regionID != globalMarketRegion {
		if fa, ferr := app.loadRegionAnchors(ctx, defaultMarketRegion); ferr == nil {
			forgeAnchors = fa
		}
	}

	// The typicals' anchors, read before the write replaces the rows
	// they come from.
	anchors, err := app.typicalAnchors(ctx, regionID, res.changed, now)
	if err != nil {
		return res, fmt.Errorf("typical anchors: %w", err)
	}
	statsByType := make(map[int64]regionTypeStats, len(res.changed))
	bookByType := make(map[int64][]bookRow, len(res.changed))
	stations := make(map[stationKey]*stationAccum)
	itemPrices := make([]pricing.ItemPrice, 0, len(res.changed))
	priceByType := make(map[int64]pricing.ItemPrice, len(res.changed))
	hub := app.buyWalkTarget(ctx, regionID)
	for _, typeID := range res.changed {
		tb := nb.types[typeID]
		var anchorPtr, hubAnchorPtr *pricing.HistoryAnchor
		if a, ok := regionAnchors[typeID]; ok {
			cp := a
			anchorPtr = &cp
		}
		if fa, ok := forgeAnchors[typeID]; ok {
			cp := fa
			hubAnchorPtr = &cp
		}
		var dailyVol float64
		if anchorPtr != nil {
			dailyVol = anchorPtr.DailyVolume14d
		}
		qBuyTarget := pricing.TargetFillDepth(dailyVol)
		sellsAsc := bookOrdersToPricing(tb, false)
		buysDesc := bookOrdersToPricing(tb, true)
		if ip, ok := pricing.ComputeItemPrice(int32(regionID), int32(typeID), sellsAsc, buysDesc, anchorPtr, hubAnchorPtr, hub, now); ok {
			itemPrices = append(itemPrices, ip)
			priceByType[typeID] = ip
		}
		st, rows := typeFigures(tb, anchors[typeID], qBuyTarget)
		statsByType[typeID] = st
		if aggregate {
			// A made-up region's book is held in memory only: the
			// item page and appraisal read the held book at any age.
			continue
		}
		bookByType[typeID] = rows
		for loc, acc := range typeStations(tb, st.sell.Trim.Anchor, st.buy.Trim.Anchor, qBuyTarget) {
			stations[stationKey{LocationID: loc, TypeID: typeID}] = acc
		}
	}
	// History carry-forward for items traded within the history's life
	// (MaxAnchorCarryDays) that currently have no live orders (a buyout, a
	// rare item between listings): their own record of real trades keeps
	// speaking, ahead of any outside aggregate (Nate 2026-12-03).
	carryTypes := res.gone
	if res.full {
		carryTypes = make([]int64, 0)
		for tID := range regionAnchors {
			if nb.types[tID] == nil {
				carryTypes = append(carryTypes, tID)
			}
		}
	}
	for _, tID := range carryTypes {
		if nb.types[tID] != nil {
			continue
		}
		a, ok := regionAnchors[tID]
		if !ok || now.Sub(a.LastHistoryDate) > time.Duration(pricing.MaxAnchorCarryDays*24)*time.Hour {
			continue
		}
		cp := a
		if ip, ok := pricing.ComputeItemPrice(int32(regionID), int32(tID), nil, nil, &cp, nil, pricing.BuyTarget{}, now); ok {
			itemPrices = append(itemPrices, ip)
			priceByType[tID] = ip
		}
	}
	res.itemPrices = itemPrices
	stationKeys := make([]stationKey, 0, len(stations))
	for k := range stations {
		stationKeys = append(stationKeys, k)
	}
	sort.Slice(stationKeys, func(i, j int) bool {
		if stationKeys[i].LocationID != stationKeys[j].LocationID {
			return stationKeys[i].LocationID < stationKeys[j].LocationID
		}
		return stationKeys[i].TypeID < stationKeys[j].TypeID
	})

	// Station leaderboard figures (P5), from the whole book: one row
	// per station with the player open-order count and open ISK value
	// per side, so the leaderboard page never aggregates at render.
	// NPC-seeded orders (duration > 90 days; EVE player orders cap at
	// 90 days while NPC BPO and skillbook orders carry 365-day
	// durations) are excluded so permanent NPC stock at empire school
	// and shipyard stations cannot outrank real trading hubs. Only
	// player orders priced inside each item's Low90..High90 band and
	// within 5x of the median (plus the item's traded-history anchor,
	// or The Forge's stored Mark on thin books with no history) count
	// toward open value so outlier listings cannot distort
	// rankings.
	const maxPlayerOrderDuration = 90
	type stationLeaderAccum struct {
		sellOrders, buyOrders int64
		sellValue, buyValue   float64
		tradeWorth            float64
	}
	leaderAcc := make(map[int64]*stationLeaderAccum)
	leaderTypes := nb.types
	if aggregate {
		leaderTypes = nil
	}
	// Items with no traded history here or in The Forge fall back to The
	// Forge's stored Mark on thin sides (the item's own unanchored Mark is
	// its best price, so a bait order would set its own band).
	var forgeMarks map[int64]float64
	if regionID != defaultMarketRegion && regionID != globalMarketRegion {
		var unanchored []int64
		for typeID := range leaderTypes {
			if regionAnchors[typeID].HMid <= 0 && forgeAnchors[typeID].HMid <= 0 {
				unanchored = append(unanchored, typeID)
			}
		}
		forgeMarks = app.storedForgeMarks(ctx, unanchored)
	}
	for typeID, tb := range leaderTypes {
		// Anchor band from unified Layer 2/3 (identical in normal and
		// LOW_RAM_MODE). Only an anchored Mark counts.
		var refMid float64
		if ip, ok := priceByType[typeID]; ok && ip.Mark > 0 && ip.HMid > 0 {
			refMid = ip.Mark
		} else if a, ok := regionAnchors[typeID]; ok && a.HMid > 0 {
			refMid = a.HMid
		} else if fa, ok := forgeAnchors[typeID]; ok && fa.HMid > 0 {
			refMid = fa.HMid
		}
		// Track per-station filtered depth weight for allocating regional
		// DailyVolume14d * HMid trade worth across stations in this region.
		var itemTradeWorth float64
		if a, ok := regionAnchors[typeID]; ok && a.DailyVolume14d > 0 && a.HMid > 0 {
			itemTradeWorth = a.DailyVolume14d * a.HMid
		}
		var stationDepthShare map[int64]float64
		var totalDepthShare float64
		if itemTradeWorth > 0 {
			stationDepthShare = make(map[int64]float64)
		}

		for _, side := range [][]bookOrder{tb.sells, tb.buys} {
			if len(side) == 0 {
				continue
			}
			playerSide := filterPlayerOrders(side, maxPlayerOrderDuration)
			if len(playerSide) == 0 {
				continue
			}
			low90, high90 := bookSideBand90(playerSide)
			if len(playerSide) >= 3 {
				if med := medianBookPrice(playerSide); med > 0 {
					if low90 < med/5 {
						low90 = med / 5
					}
					if high90 > med*5 {
						high90 = med * 5
					}
				}
			}
			ref := refMid
			if ref <= 0 && len(playerSide) < 10 {
				ref = forgeMarks[typeID]
			}
			if ref > 0 {
				if low90 < ref/5 {
					low90 = ref / 5
				}
				if high90 > ref*5 {
					high90 = ref * 5
				}
			}
			for _, o := range playerSide {
				if o.LocationID <= 0 {
					continue
				}
				acc := leaderAcc[o.LocationID]
				if acc == nil {
					acc = &stationLeaderAccum{}
					leaderAcc[o.LocationID] = acc
				}
				inBand := o.Price >= low90 && o.Price <= high90
				val := o.Price * float64(o.VolumeRemain)
				if o.IsBuy {
					acc.buyOrders++
					if inBand {
						acc.buyValue += val
						if stationDepthShare != nil {
							stationDepthShare[o.LocationID] += val
							totalDepthShare += val
						}
					}
				} else {
					acc.sellOrders++
					if inBand {
						acc.sellValue += val
						if stationDepthShare != nil {
							stationDepthShare[o.LocationID] += val
							totalDepthShare += val
						}
					}
				}
			}
		}
		if itemTradeWorth > 0 && totalDepthShare > 0 {
			for loc, share := range stationDepthShare {
				if acc := leaderAcc[loc]; acc != nil {
					acc.tradeWorth += itemTradeWorth * (share / totalDepthShare)
				}
			}
		}
	}
	leaderKeys := make([]int64, 0, len(leaderAcc))
	for loc := range leaderAcc {
		leaderKeys = append(leaderKeys, loc)
	}
	sort.Slice(leaderKeys, func(i, j int) bool { return leaderKeys[i] < leaderKeys[j] })

	// Station heat (schema 120): the station bests this sweep
	// replaces. From the previous book when one is held, otherwise
	// from the stored rows.
	oldBests := make(map[stationKey]stationAccum)
	if ob != nil && !aggregate {
		for _, typeID := range res.changed {
			if tb := ob.types[typeID]; tb != nil {
				// Only the bests are read: no anchors needed, and the
				// same margin-scam rule as the new bests.
				fill := pricing.TargetFillDepth(regionAnchors[typeID].DailyVolume14d)
				for loc, acc := range typeStations(tb, 0, 0, fill) {
					oldBests[stationKey{LocationID: loc, TypeID: typeID}] = *acc
				}
			}
		}
	}

	// The region's stats rows are this transaction's alone: the history
	// writer, which also updates them, waits for it (regionStatLock).
	statLock := app.regionStatLock(regionID)
	statLock.Lock()
	defer statLock.Unlock()
	tx, err := app.pool.Begin(ctx)
	if err != nil {
		return res, err
	}
	defer tx.Rollback(ctx)
	// The batch store runs the trends refresh over the whole
	// region on a cold full write; it gets its own ceiling so the
	// tight server-wide timeout never rolls the sweep back.
	if _, err := tx.Exec(ctx, "SET LOCAL statement_timeout = '120s'"); err != nil {
		return res, err
	}
	// The derived refreshes narrow to the written items with an
	// optional type list (empty means all). A cached generic plan
	// cannot see which, so it reads the whole region every sweep.
	if _, err := tx.Exec(ctx, setLocalCustomPlans); err != nil {
		return res, err
	}
	qtx := app.queries.WithTx(tx)

	if ob == nil && !aggregate {
		oldRows, err := tx.Query(ctx, `
			SELECT location_id, type_id, best_sell, best_buy
			FROM market_station_stats
			WHERE region_id = $1
		`, regionID)
		if err != nil {
			return res, err
		}
		for oldRows.Next() {
			var loc, typ int64
			var acc stationAccum
			if err := oldRows.Scan(&loc, &typ, &acc.BestSell, &acc.BestBuy); err != nil {
				oldRows.Close()
				return res, err
			}
			oldBests[stationKey{LocationID: loc, TypeID: typ}] = acc
		}
		oldRows.Close()
		if err := oldRows.Err(); err != nil {
			return res, err
		}
	}

	if res.full {
		if err := qtx.DeleteMarketRegionStatsByRegion(ctx, regionID); err != nil {
			return res, err
		}
		if err := qtx.DeleteMarketStationStatsByRegion(ctx, regionID); err != nil {
			return res, err
		}
		if err := pruneDailyStats(ctx, qtx, regionID, now); err != nil {
			return res, fmt.Errorf("prune daily stats: %w", err)
		}
	} else {
		if len(res.gone) > 0 {
			if _, err := tx.Exec(ctx, `DELETE FROM market_region_stats WHERE region_id = $1 AND type_id = ANY($2::bigint[])`, regionID, res.gone); err != nil {
				return res, err
			}
		}
		// Only the station rows of the touched items that left their
		// station go; the rest are upserted below, where a row whose
		// figures did not change is not written again (schema 218).
		keepLocs := make([]int64, len(stationKeys))
		keepTypes := make([]int64, len(stationKeys))
		for i, k := range stationKeys {
			keepLocs[i], keepTypes[i] = k.LocationID, k.TypeID
		}
		if _, err := tx.Exec(ctx, `
			DELETE FROM market_station_stats s
			WHERE s.region_id = $1 AND s.type_id = ANY($2::bigint[])
			  AND NOT EXISTS (
			      SELECT 1 FROM unnest($3::bigint[], $4::bigint[]) AS k(location_id, type_id)
			      WHERE k.location_id = s.location_id AND k.type_id = s.type_id
			  )`, regionID, touched, keepLocs, keepTypes); err != nil {
			return res, err
		}
	}

	for start := 0; start < len(res.changed); start += sweepBatchSize {
		end := min(start+sweepBatchSize, len(res.changed))
		chunk := res.changed[start:end]
		n := len(chunk)
		bestSells := make([]float64, n)
		typSells := make([]float64, n)
		sellBands := make([]float64, n)
		bestBuys := make([]float64, n)
		typBuys := make([]float64, n)
		buyBands := make([]float64, n)
		sellOrds := make([]int64, n)
		buyOrds := make([]int64, n)
		sellVols := make([]int64, n)
		buyVols := make([]int64, n)
		avgVols := make([]float64, n)
		sellAvgs := make([]float64, n)
		sellMaxes := make([]float64, n)
		sellP5s := make([]float64, n)
		sellDevs := make([]float64, n)
		buyAvgs := make([]float64, n)
		buyMins := make([]float64, n)
		buyP5s := make([]float64, n)
		buyDevs := make([]float64, n)
		sellFars := make([]int16, n)
		buyFars := make([]int16, n)
		sellExpLos := make([]float64, n)
		sellExpHis := make([]float64, n)
		buyExpLos := make([]float64, n)
		buyExpHis := make([]float64, n)
		for i, typeID := range chunk {
			st := statsByType[typeID]
			bestSells[i] = st.sell.Best
			typSells[i] = st.sell.Median
			sellBands[i] = st.sell.High90
			bestBuys[i] = st.buy.Best
			typBuys[i] = st.buy.Median
			buyBands[i] = st.buy.Low90
			sellOrds[i] = st.sell.Orders
			buyOrds[i] = st.buy.Orders
			sellVols[i] = st.sellVolume
			buyVols[i] = st.buyVolume
			avgVols[i] = nb.avgVolume[typeID]
			sellAvgs[i] = st.sell.Avg
			sellMaxes[i] = st.sell.Far
			sellP5s[i] = st.sell.P5
			sellDevs[i] = st.sell.StdDev
			buyAvgs[i] = st.buy.Avg
			buyMins[i] = st.buy.Far
			buyP5s[i] = st.buy.P5
			buyDevs[i] = st.buy.StdDev
			sellFars[i] = st.sell.Trim.flags()
			buyFars[i] = st.buy.Trim.flags()
			sellExpLos[i], sellExpHis[i] = st.sellExpect[0], st.sellExpect[1]
			buyExpLos[i], buyExpHis[i] = st.buyExpect[0], st.buyExpect[1]
		}
		if _, err := tx.Exec(ctx, `
			INSERT INTO market_region_stats (region_id, type_id, best_sell, typical_sell, sell_band, best_buy, typical_buy, buy_band, sell_orders, buy_orders, sell_volume, buy_volume, avg_daily_volume, updated_at,
				sell_avg, sell_max, sell_p5, sell_stddev, buy_avg, buy_min, buy_p5, buy_stddev,
				sell_far, buy_far, sell_expect_lo, sell_expect_hi, buy_expect_lo, buy_expect_hi)
			SELECT $1, unnest($2::bigint[]), unnest($3::float8[]), unnest($4::float8[]), unnest($5::float8[]), unnest($6::float8[]), unnest($7::float8[]), unnest($8::float8[]), unnest($9::bigint[]), unnest($10::bigint[]), unnest($11::bigint[]), unnest($12::bigint[]), unnest($13::float8[]), $14,
				unnest($15::float8[]), unnest($16::float8[]), unnest($17::float8[]), unnest($18::float8[]), unnest($19::float8[]), unnest($20::float8[]), unnest($21::float8[]), unnest($22::float8[]),
				unnest($23::smallint[]), unnest($24::smallint[]), unnest($25::float8[]), unnest($26::float8[]), unnest($27::float8[]), unnest($28::float8[])
			ON CONFLICT (region_id, type_id) DO UPDATE SET
				best_sell        = excluded.best_sell,
				typical_sell     = excluded.typical_sell,
				sell_band        = excluded.sell_band,
				best_buy         = excluded.best_buy,
				typical_buy      = excluded.typical_buy,
				buy_band         = excluded.buy_band,
				sell_orders      = excluded.sell_orders,
				buy_orders       = excluded.buy_orders,
				sell_volume      = excluded.sell_volume,
				buy_volume       = excluded.buy_volume,
				avg_daily_volume = excluded.avg_daily_volume,
				updated_at       = excluded.updated_at,
				sell_avg         = excluded.sell_avg,
				sell_max         = excluded.sell_max,
				sell_p5          = excluded.sell_p5,
				sell_stddev      = excluded.sell_stddev,
				buy_avg          = excluded.buy_avg,
				buy_min          = excluded.buy_min,
				buy_p5           = excluded.buy_p5,
				buy_stddev       = excluded.buy_stddev,
				sell_far         = excluded.sell_far,
				buy_far          = excluded.buy_far,
				sell_expect_lo   = excluded.sell_expect_lo,
				sell_expect_hi   = excluded.sell_expect_hi,
				buy_expect_lo    = excluded.buy_expect_lo,
				buy_expect_hi    = excluded.buy_expect_hi
		`, regionID, chunk, bestSells, typSells, sellBands,
			bestBuys, typBuys, buyBands, sellOrds,
			buyOrds, sellVols, buyVols, avgVols, now,
			sellAvgs, sellMaxes, sellP5s, sellDevs,
			buyAvgs, buyMins, buyP5s, buyDevs,
			sellFars, buyFars, sellExpLos, sellExpHis, buyExpLos, buyExpHis); err != nil {
			return res, err
		}
		if _, err := tx.Exec(ctx, `
			INSERT INTO market_region_stats_daily (region_id, type_id, day, best_sell, typical_sell, sell_band, best_buy, typical_buy, buy_band, sell_orders, buy_orders, sell_volume, buy_volume,
				sell_avg, sell_max, sell_p5, sell_stddev, buy_avg, buy_min, buy_p5, buy_stddev)
			SELECT $1, unnest($2::bigint[]), $3, unnest($4::float8[]), unnest($5::float8[]), unnest($6::float8[]), unnest($7::float8[]), unnest($8::float8[]), unnest($9::float8[]), unnest($10::bigint[]), unnest($11::bigint[]), unnest($12::bigint[]), unnest($13::bigint[]),
				unnest($14::float8[]), unnest($15::float8[]), unnest($16::float8[]), unnest($17::float8[]), unnest($18::float8[]), unnest($19::float8[]), unnest($20::float8[]), unnest($21::float8[])
			ON CONFLICT (region_id, type_id, day) DO UPDATE SET
				best_sell    = excluded.best_sell,
				typical_sell = excluded.typical_sell,
				sell_band    = excluded.sell_band,
				best_buy     = excluded.best_buy,
				typical_buy  = excluded.typical_buy,
				buy_band     = excluded.buy_band,
				sell_orders  = excluded.sell_orders,
				buy_orders   = excluded.buy_orders,
				sell_volume  = excluded.sell_volume,
				buy_volume   = excluded.buy_volume,
				sell_avg     = excluded.sell_avg,
				sell_max     = excluded.sell_max,
				sell_p5      = excluded.sell_p5,
				sell_stddev  = excluded.sell_stddev,
				buy_avg      = excluded.buy_avg,
				buy_min      = excluded.buy_min,
				buy_p5       = excluded.buy_p5,
				buy_stddev   = excluded.buy_stddev
		`, regionID, chunk, day, bestSells, typSells, sellBands,
			bestBuys, typBuys, buyBands, sellOrds,
			buyOrds, sellVols, buyVols,
			sellAvgs, sellMaxes, sellP5s, sellDevs,
			buyAvgs, buyMins, buyP5s, buyDevs); err != nil {
			return res, err
		}
	}

	// Batch-upsert Layer 3 ItemPrice snapshots in the same sweep transaction
	// so every consumer sees consistent prices beside region stats.
	if len(itemPrices) > 0 {
		if err := upsertItemPricesTx(ctx, qtx, regionID, itemPrices, now); err != nil {
			return res, fmt.Errorf("upsert item prices: %w", err)
		}
	}
	if !res.full && len(res.gone) > 0 {
		// Drop microstructure rows for types that left both book and 30d history.
		var drop []int64
		for _, tID := range res.gone {
			if _, carried := priceByType[tID]; !carried {
				drop = append(drop, tID)
			}
		}
		if len(drop) > 0 {
			if _, err := tx.Exec(ctx, `DELETE FROM market_item_prices WHERE region_id = $1 AND type_id = ANY($2::bigint[]) AND source = 'region_microstructure'`, regionID, drop); err != nil {
				return res, err
			}
		}
	}
	if res.full && !aggregate {
		// A full rewrite holds every type the book (or its carried history)
		// still prices: any other own row is a type that left the book, and
		// goes, as the resident store drops it. The region's verified stamp
		// then vouches only for rows the sweep still stands behind.
		kept := make([]int64, 0, len(priceByType))
		for tID := range priceByType {
			kept = append(kept, tID)
		}
		if _, err := tx.Exec(ctx, `DELETE FROM market_item_prices WHERE region_id = $1 AND source = 'region_microstructure' AND type_id <> ALL($2::bigint[])`, regionID, kept); err != nil {
			return res, err
		}
	}

	// The figures derived from the daily rows, for the written items
	// (every item on a full write: an empty list means all).
	scope := res.changed
	if res.full {
		scope = []int64{}
	}
	// The hub extras (ranked movers, the change feed, LP offer values,
	// basket values) are written for the hubs and the global market
	// only; the surfaces that read them offer only those regions.
	extras := storesHubExtras(regionID)
	// When the ranked movers statement below starts (noteMoversBuilt).
	var moversAt time.Time
	if len(res.changed) > 0 {
		// The stat pack's trend and mover figures (schemas 101, 188, 189),
		// so a reader never sees today's prices beside yesterday's trends.
		if _, err := qtx.RefreshMarketStatPackTrends(ctx, db.RefreshMarketStatPackTrendsParams{
			RegionID: regionID, Today: now, TypeIds: scope,
		}); err != nil {
			return res, fmt.Errorf("stat pack trends: %w", err)
		}
		// The figures from market history, beside the trends: from
		// memory, or from the table on a low-RAM install.
		if err := app.setRegionHistoryFigures(ctx, qtx, regionID, scope, now); err != nil {
			return res, fmt.Errorf("history figures: %w", err)
		}
		// The estimated value's daily close (schema 215) and how it moved
		// (schema 214), in every region, before the ranked movers rank on
		// it: the watchlist and its alerts read it wherever they watch.
		if _, err := qtx.SetMarketRegionStatsDailyMarks(ctx, db.SetMarketRegionStatsDailyMarksParams{
			RegionID: regionID, Day: day, TypeIds: scope,
		}); err != nil {
			return res, fmt.Errorf("daily value closes: %w", err)
		}
		if _, err := qtx.RefreshMarketValueMoves(ctx, db.RefreshMarketValueMovesParams{
			RegionID: regionID, Today: now, TypeIds: scope, Now: now,
		}); err != nil {
			return res, fmt.Errorf("value moves: %w", err)
		}
		// Ranked movers (schema 189), so Trends and Market Movers
		// read stored rows in rank order with LIMIT only.
		if extras {
			moversAt = time.Now()
			if err := refreshMarketMoversRankedTx(ctx, qtx, regionID, now); err != nil {
				return res, fmt.Errorf("ranked movers: %w", err)
			}
		}
		// The change feed (schema 106) compares the traded history
		// medians (and trailing 7-day supply/spread baseline), gated
		// by the shared ISK/trade floors and hub-scaled threshold.
		if extras {
			if _, err := qtx.DetectMarketChanges(ctx, db.DetectMarketChangesParams{
				RegionID:  regionID,
				Day:       day,
				Now:       now,
				MinMove:   markethistory.DefaultChangeMinMove(regionID),
				MinIsk:    float64(markethistory.DefaultMinISK(regionID)),
				MinTrades: float64(markethistory.DefaultMinTrades),
				TypeIds:   scope,
			}); err != nil {
				return res, fmt.Errorf("change feed: %w", err)
			}
		}
	}
	if extras {
		if err := qtx.PruneMarketChanges(ctx, db.PruneMarketChangesParams{
			RegionID: regionID, BeforeDay: now.AddDate(0, 0, -marketChangeKeepDays).Format("2006-01-02"),
		}); err != nil {
			return res, fmt.Errorf("change feed prune: %w", err)
		}
	}
	// LP offer values (schema 102) read the stat pack just written,
	// behind a savepoint: the LP rebuild is a secondary surface, and
	// its failure must not roll back the region's whole sweep. Reconcile
	// the whole region on a full sweep or the first sweep since start,
	// then update only offers affected by moved types.
	needFullLP := res.full || !app.lpRegionRefreshed(regionID)
	lpRefreshedOK := false
	if extras {
		if _, err := tx.Exec(ctx, "SAVEPOINT lp_values"); err != nil {
			return res, err
		}
		var lpErr error
		if needFullLP {
			lpErr = app.refreshLPOfferValues(ctx, qtx, regionID, now)
		} else {
			lpErr = app.refreshLPOfferValuesForTypes(ctx, qtx, regionID, touched, now)
		}
		if lpErr != nil {
			logging.Errorf("worker: lp offer values in sweep of %s: %v", marketRegionLabel(regionID), lpErr)
			if _, err := tx.Exec(ctx, "ROLLBACK TO SAVEPOINT lp_values"); err != nil {
				return res, fmt.Errorf("lp offer values: %w", err)
			}
		} else if _, err := tx.Exec(ctx, "RELEASE SAVEPOINT lp_values"); err != nil {
			return res, err
		} else {
			lpRefreshedOK = true
		}
	}

	for start := 0; start < len(stationKeys); start += sweepBatchSize {
		end := min(start+sweepBatchSize, len(stationKeys))
		chunk := stationKeys[start:end]
		n := len(chunk)
		locIDs := make([]int64, n)
		sTypeIDs := make([]int64, n)
		bestSells := make([]float64, n)
		bestBuys := make([]float64, n)
		typSells := make([]float64, n)
		typBuys := make([]float64, n)
		sellOrds := make([]int64, n)
		buyOrds := make([]int64, n)
		sellVols := make([]int64, n)
		buyVols := make([]int64, n)
		for i, k := range chunk {
			sacc := stations[k]
			locIDs[i] = k.LocationID
			sTypeIDs[i] = k.TypeID
			bestSells[i] = sacc.BestSell
			bestBuys[i] = sacc.BestBuy
			typSells[i] = sacc.TypicalSell
			typBuys[i] = sacc.TypicalBuy
			sellOrds[i] = sacc.SellOrders
			buyOrds[i] = sacc.BuyOrders
			sellVols[i] = sacc.SellVolume
			buyVols[i] = sacc.BuyVolume
		}
		if _, err := tx.Exec(ctx, `
			INSERT INTO market_station_stats (location_id, region_id, type_id, best_sell, best_buy, typical_sell, typical_buy, sell_orders, buy_orders, sell_volume, buy_volume, updated_at)
			SELECT n.location_id, $2, n.type_id, n.best_sell, n.best_buy, n.typical_sell, n.typical_buy, n.sell_orders, n.buy_orders, n.sell_volume, n.buy_volume, $12
			FROM unnest($1::bigint[], $3::bigint[], $4::float8[], $5::float8[], $6::float8[], $7::float8[], $8::bigint[], $9::bigint[], $10::bigint[], $11::bigint[])
			     AS n(location_id, type_id, best_sell, best_buy, typical_sell, typical_buy, sell_orders, buy_orders, sell_volume, buy_volume)
			-- Unchanged rows are filtered out here (schema 218): ON CONFLICT
			-- locks every row it meets, and each lock is written to the WAL.
			LEFT JOIN market_station_stats cur ON cur.location_id = n.location_id AND cur.type_id = n.type_id
			WHERE cur.location_id IS NULL
			   OR (cur.region_id, cur.best_sell, cur.best_buy, cur.typical_sell, cur.typical_buy,
			       cur.sell_orders, cur.buy_orders, cur.sell_volume, cur.buy_volume)
			      IS DISTINCT FROM ($2::bigint, n.best_sell, n.best_buy, n.typical_sell, n.typical_buy,
			       n.sell_orders, n.buy_orders, n.sell_volume, n.buy_volume)
			ON CONFLICT (location_id, type_id) DO UPDATE SET
				region_id    = excluded.region_id,
				best_sell    = excluded.best_sell,
				best_buy     = excluded.best_buy,
				typical_sell = excluded.typical_sell,
				typical_buy  = excluded.typical_buy,
				sell_orders  = excluded.sell_orders,
				buy_orders   = excluded.buy_orders,
				sell_volume  = excluded.sell_volume,
				buy_volume   = excluded.buy_volume,
				updated_at   = excluded.updated_at
			WHERE (market_station_stats.region_id, market_station_stats.best_sell, market_station_stats.best_buy,
			       market_station_stats.typical_sell, market_station_stats.typical_buy,
			       market_station_stats.sell_orders, market_station_stats.buy_orders,
			       market_station_stats.sell_volume, market_station_stats.buy_volume)
			      IS DISTINCT FROM (excluded.region_id, excluded.best_sell, excluded.best_buy,
			       excluded.typical_sell, excluded.typical_buy,
			       excluded.sell_orders, excluded.buy_orders,
			       excluded.sell_volume, excluded.buy_volume)
		`, locIDs, regionID, sTypeIDs, bestSells, bestBuys,
			typSells, typBuys, sellOrds, buyOrds,
			sellVols, buyVols, now); err != nil {
			return res, err
		}
	}
	res.stationRows = len(stationKeys)
	// Station heat (schema 120): a station's fresh best sell below
	// the best it replaces, or its fresh best buy above it, is one
	// beat against the book there. Log this pass's beats, restate
	// the region's trailing 12 hour counts from the log, and prune
	// log rows a day old, all inside the sweep transaction.
	var beatLocs, beatTypes, beatBuys []int64
	for _, k := range stationKeys {
		old, ok := oldBests[k]
		if !ok {
			continue
		}
		acc := stations[k]
		if acc.BestSell > 0 && old.BestSell > 0 && acc.BestSell < old.BestSell {
			beatLocs, beatTypes, beatBuys = append(beatLocs, k.LocationID), append(beatTypes, k.TypeID), append(beatBuys, 0)
		}
		if acc.BestBuy > 0 && old.BestBuy > 0 && acc.BestBuy > old.BestBuy {
			beatLocs, beatTypes, beatBuys = append(beatLocs, k.LocationID), append(beatTypes, k.TypeID), append(beatBuys, 1)
		}
	}
	if len(beatLocs) > 0 {
		if _, err := tx.Exec(ctx, `
			INSERT INTO market_best_beats (location_id, region_id, type_id, is_buy_order, at)
			SELECT unnest($1::bigint[]), $2, unnest($3::bigint[]), unnest($4::bigint[]), $5
		`, beatLocs, regionID, beatTypes, beatBuys, now); err != nil {
			return res, err
		}
	}
	// Restated as a merge (schema 218): a count that did not change is
	// not written again and only pairs with no beats left are deleted.
	if _, err := tx.Exec(ctx, `
		WITH fresh AS (
			SELECT location_id, region_id, type_id, is_buy_order, COUNT(*) AS beats_12h
			FROM market_best_beats
			WHERE region_id = $1 AND at >= $2
			GROUP BY location_id, region_id, type_id, is_buy_order
		),
		upserted AS (
			INSERT INTO market_station_heat AS h (location_id, region_id, type_id, is_buy_order, beats_12h, computed_at)
			SELECT f.location_id, f.region_id, f.type_id, f.is_buy_order, f.beats_12h, $3
			FROM fresh f
			-- Unchanged pairs are filtered out here: ON CONFLICT locks every
			-- row it meets, and each lock is written to the WAL.
			LEFT JOIN market_station_heat cur
			  ON cur.location_id = f.location_id AND cur.type_id = f.type_id AND cur.is_buy_order = f.is_buy_order
			WHERE cur.location_id IS NULL OR (cur.region_id, cur.beats_12h) IS DISTINCT FROM (f.region_id, f.beats_12h)
			ON CONFLICT (location_id, type_id, is_buy_order) DO UPDATE SET
				region_id   = EXCLUDED.region_id,
				beats_12h   = EXCLUDED.beats_12h,
				computed_at = EXCLUDED.computed_at
			WHERE (h.region_id, h.beats_12h) IS DISTINCT FROM (EXCLUDED.region_id, EXCLUDED.beats_12h)
			RETURNING 1
		)
		DELETE FROM market_station_heat h
		WHERE h.region_id = $1
		  AND NOT EXISTS (
		      SELECT 1 FROM fresh f
		      WHERE f.location_id = h.location_id AND f.type_id = h.type_id AND f.is_buy_order = h.is_buy_order
		  )
	`, regionID, now.Add(-12*time.Hour), now); err != nil {
		return res, err
	}
	if _, err := tx.Exec(ctx, `DELETE FROM market_best_beats WHERE region_id = $1 AND at < $2`,
		regionID, now.Add(-24*time.Hour)); err != nil {
		return res, err
	}

	// The stored top orders of every written item, beside the stats
	// distilled from the same book: only the rows that changed.
	if !aggregate {
		up, del, err := writeBookOrderDiff(ctx, tx, regionID, res.full, res.changed, res.gone, bookByType, now)
		if err != nil {
			return res, fmt.Errorf("book orders: %w", err)
		}
		logging.Debugf("market: region %d stored book: %d rows written, %d removed", regionID, up, del)
	}

	if err := qtx.DeleteMarketStationLeaderboardByRegion(ctx, regionID); err != nil {
		return res, err
	}
	for start := 0; start < len(leaderKeys); start += sweepBatchSize {
		end := min(start+sweepBatchSize, len(leaderKeys))
		chunk := leaderKeys[start:end]
		n := len(chunk)
		locIDs := make([]int64, n)
		sellOrds := make([]int64, n)
		buyOrds := make([]int64, n)
		sellVals := make([]float64, n)
		buyVals := make([]float64, n)
		openOrds := make([]int64, n)
		openVals := make([]float64, n)
		tradeWorths := make([]float64, n)
		for i, loc := range chunk {
			acc := leaderAcc[loc]
			locIDs[i] = loc
			sellOrds[i] = acc.sellOrders
			buyOrds[i] = acc.buyOrders
			sellVals[i] = acc.sellValue
			buyVals[i] = acc.buyValue
			openOrds[i] = acc.sellOrders + acc.buyOrders
			openVals[i] = acc.sellValue + acc.buyValue
			tradeWorths[i] = acc.tradeWorth
		}
		if _, err := tx.Exec(ctx, `
			INSERT INTO market_station_leaderboard (region_id, location_id, sell_orders, buy_orders, sell_value, buy_value, open_orders, open_value, trade_worth, updated_at)
			SELECT $1, unnest($2::bigint[]), unnest($3::bigint[]), unnest($4::bigint[]), unnest($5::float8[]), unnest($6::float8[]), unnest($7::bigint[]), unnest($8::float8[]), unnest($9::float8[]), $10
			ON CONFLICT (region_id, location_id) DO UPDATE SET
				sell_orders = excluded.sell_orders,
				buy_orders  = excluded.buy_orders,
				sell_value  = excluded.sell_value,
				buy_value   = excluded.buy_value,
				open_orders = excluded.open_orders,
				open_value  = excluded.open_value,
				trade_worth = excluded.trade_worth,
				updated_at  = excluded.updated_at
		`, regionID, locIDs, sellOrds, buyOrds,
			sellVals, buyVals, openOrds, openVals, tradeWorths, now); err != nil {
			return res, err
		}
	}
	// Every type in the region's book is verified as of now,
	// changed or not (schema 198). Inside the same transaction,
	// so a reader never sees new figures beside a stale stamp.
	if err := qtx.UpsertMarketRegionSweep(ctx, db.UpsertMarketRegionSweepParams{RegionID: regionID, SweptAt: now}); err != nil {
		return res, err
	}
	if err := tx.Commit(ctx); err != nil {
		return res, err
	}
	app.noteRegionVerified(regionID, now)
	res.sweptAt = now
	if !moversAt.IsZero() {
		app.noteMoversBuilt(regionID, moversAt)
	}
	if pointSeed {
		app.markRegionSeeded(ctx, pointTrendSeedKind, regionID)
	}
	if trimSeed {
		app.markRegionSeeded(ctx, typicalTrimSeedKind, regionID)
	}
	if pricingSeed {
		app.markRegionSeeded(ctx, pricingSeedKind, regionID)
	}
	if anchorRewrite {
		app.markRegionSeeded(ctx, pricingAnchorRewriteKind, regionID)
	}
	if valueMovesSeed {
		app.markRegionSeeded(ctx, valueMovesSeedKind, regionID)
	}
	if needFullLP && lpRefreshedOK {
		app.markLPRegionRefreshed(regionID)
	}
	// Cross-hub confirmation (schema 188) runs post-commit under a
	// short mutex so concurrent hub sweeps see each other's committed
	// moves without deadlocking across regions.
	if len(res.changed) > 0 {
		if marketHubRegion(regionID) {
			app.hubConfirmMu.Lock()
			if _, err := app.queries.RefreshMarketHubConfirmation(ctx, db.RefreshMarketHubConfirmationParams{
				HubRegions: marketHubRegionIDs(), TypeIds: scope,
			}); err != nil {
				logging.Errorf("worker: hub confirmation after sweep of %s: %v", marketRegionLabel(regionID), err)
			}
			app.hubConfirmMu.Unlock()
		}
	}
	app.recordMarketFetch(ctx, regionSweepKind(regionID), fetchStateOK, "")
	return res, nil
}

// marketDailyKeepDays is how many days of daily stat rows each region
// keeps; older rows go on the region's first full write of a day.
const marketDailyKeepDays = 400

// pruneDailyStats drops regionID's daily stat rows older than
// marketDailyKeepDays before now.
func pruneDailyStats(ctx context.Context, q *db.Queries, regionID int64, now time.Time) error {
	before := now.UTC().AddDate(0, 0, -marketDailyKeepDays).Format("2006-01-02")
	return q.PruneMarketRegionStatsDaily(ctx, db.PruneMarketRegionStatsDailyParams{RegionID: regionID, Before: before})
}

// storesHubExtras reports whether a region's sweep writes the hub
// extras: ranked movers, the change feed, LP offer values and basket
// values. Only the hubs and the global market (sweptRegions) do.
func storesHubExtras(regionID int64) bool {
	for _, r := range sweptRegions {
		if r.ID == regionID {
			return true
		}
	}
	return false
}

// refreshMarketMoversRankedTx replaces one region's pre-ranked mover rows
// inside an existing transaction (region sweeps or history refreshes).
func refreshMarketMoversRankedTx(ctx context.Context, qtx *db.Queries, regionID int64, now time.Time) error {
	// A merge, not a rebuild (schema 218): unchanged ranks are not
	// written again and only ranks that left the set are deleted.
	if _, err := qtx.MergeMarketMoversRankedForRegion(ctx, db.MergeMarketMoversRankedForRegionParams{
		RegionID: regionID,
		Now:      now,
	}); err != nil {
		return err
	}
	return qtx.UpsertMarketMoversStamp(ctx, db.UpsertMarketMoversStampParams{RegionID: regionID, RankedAt: now})
}

// refreshMarketMoversRanked refreshes one region's pre-ranked mover rows
// atomically in its own transaction (rebuildDirtyMovers, after history
// ingest changed the figures they rank on).
func (app *Application) refreshMarketMoversRanked(ctx context.Context, regionID int64, now time.Time) error {
	// The region's sweep rebuilds this table inside its own transaction
	// under the same lock; without it the two delete-and-insert passes
	// race on the primary key.
	lock := app.regionStatLock(regionID)
	lock.Lock()
	defer lock.Unlock()
	tx, err := app.pool.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx)
	// Its own ceiling, like the sweep's store: the ranking reads every
	// stats row of the region.
	if _, err := tx.Exec(ctx, "SET LOCAL statement_timeout = '120s'"); err != nil {
		return err
	}
	start := time.Now()
	if err := refreshMarketMoversRankedTx(ctx, app.queries.WithTx(tx), regionID, now); err != nil {
		return err
	}
	if err := tx.Commit(ctx); err != nil {
		return err
	}
	app.noteMoversBuilt(regionID, start)
	return nil
}

// moversRebuildGap is the least time between two rebuilds of one
// region's ranked movers; history ingest asks for one after every
// window it lands, and the hubs' sweeps rebuild them every 5 minutes.
const moversRebuildGap = 5 * time.Minute

// moversRebuilds tracks the regions whose ranked movers history ingest
// left out of date (dirty, by when it asked) and when each region's
// were last rebuilt, by rebuildDirtyMovers or inside a sweep.
type moversRebuilds struct {
	mu    sync.Mutex
	dirty map[int64]time.Time
	built map[int64]time.Time
}

// markMoversDirty asks for a rebuild of regionID's ranked movers after
// the figures they rank on changed in the table. Only the regions that
// store hub extras have ranked movers.
func (app *Application) markMoversDirty(regionID int64) {
	if !storesHubExtras(regionID) {
		return
	}
	m := &app.movers
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.dirty == nil {
		m.dirty = map[int64]time.Time{}
	}
	m.dirty[regionID] = time.Now()
}

// noteMoversBuilt records a rebuild of regionID's ranked movers whose
// statement started at start. It clears a request made before then: that
// statement read the figures the request was for.
func (app *Application) noteMoversBuilt(regionID int64, start time.Time) {
	m := &app.movers
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.built == nil {
		m.built = map[int64]time.Time{}
	}
	if start.After(m.built[regionID]) {
		m.built[regionID] = start
	}
	if asked, ok := m.dirty[regionID]; ok && !asked.After(start) {
		delete(m.dirty, regionID)
	}
}

// rebuildDirtyMovers rebuilds the ranked movers of every region marked
// dirty whose last rebuild is at least moversRebuildGap old; the others
// wait for a later call. The history lane calls it once a tick, so a
// region's movers rebuild at most once per gap however many history
// windows land in it.
func (app *Application) rebuildDirtyMovers(ctx context.Context, now time.Time) {
	m := &app.movers
	m.mu.Lock()
	var due []int64
	for regionID := range m.dirty {
		if now.Sub(m.built[regionID]) >= moversRebuildGap {
			due = append(due, regionID)
		}
	}
	m.mu.Unlock()
	sort.Slice(due, func(i, j int) bool { return due[i] < due[j] })
	for _, regionID := range due {
		if ctx.Err() != nil {
			return
		}
		if err := app.refreshMarketMoversRanked(ctx, regionID, now.UTC()); err != nil {
			logging.Errorf("worker: ranked movers for region %d: %v", regionID, err)
		}
	}
}
