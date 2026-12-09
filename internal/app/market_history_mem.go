package app

// Market history in memory: every real region's daily history, each
// pair's days held in date order, loaded once when the history lane
// starts and kept in step by every write (the history lane, the
// waited-on pass, the urgent drain, a swarm peer's apply or rollback).
// A history read is compared against it, so only new or changed days
// reach the table, and each pair's 7- and 30-day figures are worked
// out here instead of by a query per read. The table stays the store a
// restart loads from. Low-RAM installs keep none of it (histMem is
// nil) and use the per-read SQL path. Universe and Trade hubs history
// is built here from its members' days (aggregateHistoryMem). History
// keeps the daily stat rows' window
// (marketDailyKeepDays): older days are never stored from an answer,
// and pruneMarketHistory drops them from the table and memory daily.

import (
	"context"
	"errors"
	"math"
	"sort"
	"sync"
	"sync/atomic"
	"time"

	"github.com/jackc/pgx/v5"

	db "evesynapse/internal/db/sqlc"
	"evesynapse/internal/esi"
	"evesynapse/internal/logging"
	"evesynapse/internal/markethistory"
	"evesynapse/internal/pricing"
)

// histDay is one stored day of one pair: the date as whole days since
// 1970-01-01 (UTC), the rest as ESI sends it.
type histDay struct {
	date                     int32
	orders                   int32
	average, highest, lowest float64
	volume                   int64
}

// historyMem is the in-memory history. A pair's slice is never changed
// in place: a write swaps in a new one, so a reader holding the old
// slice keeps a consistent copy.
type historyMem struct {
	mu     sync.RWMutex
	series map[marketKey][]histDay
	ready  atomic.Bool
	// pending holds the pairs written while the load ran: the load's
	// read may have missed them, so they are read again once it ends.
	pending map[marketKey]bool
	// failed is set when the load failed: the SQL path stays in use and
	// nothing is kept here.
	failed bool
	// unwritten holds what landed in memory and the table does not have
	// yet, per pair: the changed days, the figures and the read time.
	unwritten map[marketKey]*histUnwritten
	// version counts landings; written is the version the table holds
	// all of. Equal means there is nothing to write.
	version, written uint64
	// writeMu keeps one write at a time; wake starts the writer early.
	writeMu sync.Mutex
	wake    chan struct{}
	// done closes once the startup load finishes (ready or failed),
	// waking lanes waiting to avoid the SQL fallback during boot.
	done     chan struct{}
	doneOnce sync.Once
}

// histUnwritten is one pair's landed change the table does not have.
type histUnwritten struct {
	days    []histDay // the changed days, date order
	figures historyFigures
	anchor  *pricing.HistoryAnchor
	readAt  time.Time
}

func newHistoryMem() *historyMem {
	return &historyMem{
		series: map[marketKey][]histDay{}, pending: map[marketKey]bool{},
		unwritten: map[marketKey]*histUnwritten{}, wake: make(chan struct{}, 1),
		done: make(chan struct{}),
	}
}

// markDone closes done once, waking any lane waiting on the boot load.
func (m *historyMem) markDone() {
	m.doneOnce.Do(func() {
		if m.done != nil {
			close(m.done)
		}
	})
}

// waitHistoryMem blocks until the startup load of in-memory history
// finishes (either ready or fallen back to SQL), or ctx ends. In
// low-RAM mode (histMem is nil) it returns at once.
func (app *Application) waitHistoryMem(ctx context.Context) {
	if app.histMem == nil || app.histMem.done == nil {
		return
	}
	select {
	case <-app.histMem.done:
	case <-ctx.Done():
	}
}

// land puts one read's merged days in memory and records the change
// for the writer: days changed since the last write (a later answer's
// day replaces an earlier one), the latest figures, Layer 2 anchor and read time.
func (m *historyMem) land(key marketKey, merged, changed []histDay, f historyFigures, anchor *pricing.HistoryAnchor, at time.Time) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if len(merged) == 0 {
		delete(m.series, key)
	} else {
		m.series[key] = merged
	}
	u := m.unwritten[key]
	if u == nil {
		u = &histUnwritten{}
		m.unwritten[key] = u
	}
	if len(changed) > 0 {
		u.days, _ = mergeHistory(u.days, changed)
	}
	u.figures, u.anchor, u.readAt = f, anchor, at
	m.version++
}

// nudge starts the writer now rather than at its next tick.
func (m *historyMem) nudge() {
	select {
	case m.wake <- struct{}{}:
	default:
	}
}

// isUnwritten reports whether a pair landed in memory since the last
// write: it was read, though the table's fetch state does not say so
// yet.
func (m *historyMem) isUnwritten(key marketKey) bool {
	m.mu.RLock()
	defer m.mu.RUnlock()
	return m.unwritten[key] != nil
}

// historyUnwritten is isUnwritten for callers deciding what is due.
func (app *Application) historyUnwritten(key marketKey) bool {
	return app.historyMemOn() && app.histMem.isUnwritten(key)
}

// historyMemOn reports whether reads and writes go through the
// in-memory history: kept (not a low-RAM install) and loaded.
func (app *Application) historyMemOn() bool {
	return app.histMem != nil && app.histMem.ready.Load()
}

func (m *historyMem) get(key marketKey) []histDay {
	m.mu.RLock()
	defer m.mu.RUnlock()
	return m.series[key]
}

// notePending marks a pair written outside the in-memory copy while
// the load runs, and reports whether there is nothing more to do now:
// the load will read it, or the load failed. False once the load is
// done: the caller reads the pair back itself.
func (m *historyMem) notePending(key marketKey) bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.failed {
		return true
	}
	if m.ready.Load() {
		return false
	}
	m.pending[key] = true
	return true
}

// giveUp leaves the in-memory history off after a failed load.
func (m *historyMem) giveUp() {
	m.mu.Lock()
	m.failed = true
	m.pending = nil
	m.series = map[marketKey][]histDay{}
	m.mu.Unlock()
	m.markDone()
}

// histDate turns a stored date ("2006-01-02") into whole days since
// 1970-01-01.
func histDate(s string) (int32, bool) {
	t, err := time.Parse(time.DateOnly, s)
	if err != nil {
		return 0, false
	}
	return int32(t.Unix() / 86400), true
}

// histDateString is histDate's inverse.
func histDateString(d int32) string {
	return time.Unix(int64(d)*86400, 0).UTC().Format(time.DateOnly)
}

// histToday is today's UTC date in histDay terms.
func histToday(now time.Time) int32 {
	return int32(now.UTC().Unix() / 86400)
}

// historyCutoff is the oldest day history keeps on day now: the daily
// stat rows' window (marketDailyKeepDays).
func historyCutoff(now time.Time) int32 {
	return histToday(now) - marketDailyKeepDays
}

// daysFrom is days (date order) from cutoff on.
func daysFrom(days []histDay, cutoff int32) []histDay {
	i := sort.Search(len(days), func(i int) bool { return days[i].date >= cutoff })
	return days[i:]
}

// trim drops every pair's days before cutoff, copying what is left so
// the dropped days are freed.
func (m *historyMem) trim(cutoff int32) {
	m.mu.Lock()
	defer m.mu.Unlock()
	for k, days := range m.series {
		if len(days) == 0 || days[0].date >= cutoff {
			continue
		}
		kept := daysFrom(days, cutoff)
		if len(kept) == 0 {
			delete(m.series, k)
			continue
		}
		m.series[k] = append([]histDay(nil), kept...)
	}
}

// evictUnwanted drops from memory the pairs outside the hub regions
// (and the global PLEX market) that keep does not hold: pairs no
// want, watchlist or open order asks to refresh any more, which would
// otherwise sit here for the whole keep window. The table keeps their
// rows, and a later view asks for the pair again. A pair the table
// does not have yet stays. Returns how many pairs were dropped.
func (m *historyMem) evictUnwanted(keep map[marketKey]bool) int {
	m.mu.Lock()
	defer m.mu.Unlock()
	n := 0
	for k := range m.series {
		if _, hub := marketHubStations[k.RegionID]; hub || k.RegionID == globalMarketRegion {
			continue
		}
		if keep[k] || m.unwritten[k] != nil {
			continue
		}
		delete(m.series, k)
		n++
	}
	return n
}

// historyLoadTimeout is the statement timeout of the boot load of
// stored history into memory.
const historyLoadTimeout = "5min"

// loadHistoryMem reads every real region's stored history into memory,
// then the pairs written while it ran. It runs once, before the
// history lane's first pass; pages read the table until it is done.
func (app *Application) loadHistoryMem(ctx context.Context) error {
	m := app.histMem
	if m == nil || m.ready.Load() {
		return nil
	}
	start := time.Now()
	// The load reads every kept row (about 24 million on a full
	// install, near 30 s at boot); it gets its own ceiling so the
	// tight server-wide timeout never cuts it short and leaves the
	// whole run on the per-read SQL path.
	tx, err := app.pool.BeginTx(ctx, pgx.TxOptions{AccessMode: pgx.ReadOnly})
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx) //nolint:errcheck // read-only, nothing to keep
	if _, err := tx.Exec(ctx, "SET LOCAL statement_timeout = '"+historyLoadTimeout+"'"); err != nil {
		return err
	}
	rows, err := tx.Query(ctx, `SELECT region_id, type_id, date, average, highest, lowest, volume, order_count
		FROM market_history WHERE date >= $1 ORDER BY region_id, type_id, date`,
		histDateString(historyCutoff(time.Now())))
	if err != nil {
		return err
	}
	series := map[marketKey][]histDay{}
	var (
		cur  marketKey
		buf  []histDay
		n    int
		flip = func() {
			if len(buf) > 0 {
				series[cur] = append([]histDay(nil), buf...)
			}
			buf = buf[:0]
		}
	)
	for rows.Next() {
		var (
			r, t, vol, oc int64
			date          string
			avg, hi, lo   float64
		)
		if err := rows.Scan(&r, &t, &date, &avg, &hi, &lo, &vol, &oc); err != nil {
			rows.Close()
			return err
		}
		k := marketKey{RegionID: r, TypeID: t}
		if k != cur {
			flip()
			cur = k
		}
		d, ok := histDate(date)
		if !ok {
			continue
		}
		buf = append(buf, histDay{date: d, orders: int32(oc), average: avg, highest: hi, lowest: lo, volume: vol})
		n++
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return err
	}
	tx.Rollback(ctx) //nolint:errcheck // read-only: end it before the pending reloads
	flip()
	m.mu.Lock()
	m.series = series
	pending := m.pending
	m.pending = map[marketKey]bool{}
	m.ready.Store(true)
	m.mu.Unlock()
	for k := range pending {
		app.reloadHistoryPair(ctx, k)
	}
	m.markDone()
	logging.Infof("market history: %d rows (one item, one region, one date each) of %d pairs in memory in %s", n, len(series), time.Since(start).Round(time.Millisecond))
	return nil
}

// reloadHistoryPair reads one pair's stored days back into memory,
// after a write that did not pass through it.
func (app *Application) reloadHistoryPair(ctx context.Context, key marketKey) {
	m := app.histMem
	if m == nil || isMadeUpMarketRegion(key.RegionID) || m.notePending(key) {
		return
	}
	rows, err := app.queries.ListMarketHistoryPair(ctx, db.ListMarketHistoryPairParams{RegionID: key.RegionID, TypeID: key.TypeID})
	if err != nil {
		logging.Errorf("market history: reload %s: %v", marketFetchKind("history", key), err)
		return
	}
	cutoff := historyCutoff(time.Now())
	days := make([]histDay, 0, len(rows))
	for _, r := range rows {
		if d, ok := histDate(r.Date); ok && d >= cutoff {
			days = append(days, histDay{date: d, orders: int32(r.OrderCount), average: r.Average, highest: r.Highest, lowest: r.Lowest, volume: r.Volume})
		}
	}
	// Days that landed here and are not in the table yet stay on top.
	m.mu.Lock()
	if u := m.unwritten[key]; u != nil {
		days, _ = mergeHistory(days, u.days)
	}
	if len(days) == 0 {
		delete(m.series, key)
	} else {
		m.series[key] = days
	}
	m.mu.Unlock()
	if len(days) > 0 {
		now := time.Now().UTC()
		if a, ok := pricing.ComputeHistoryAnchor(int32(key.RegionID), int32(key.TypeID), histDaysToPricingBars(days), now); ok {
			if err := upsertHistoryAnchorsTx(ctx, app.queries, key.RegionID, []pricing.HistoryAnchor{a}, now); err != nil {
				logging.Errorf("market history: upsert anchor reload %s: %v", marketFetchKind("history", key), err)
			}
			if app.anchorStore != nil && app.isIndexedPricingRegion(key.RegionID) {
				app.anchorStore.put(a, true)
			}
		}
	}
}

// ReloadMarketHistory is reloadHistoryPair for the swarm module, after
// a peer's history landed or was rolled back.
func (app *Application) ReloadMarketHistory(ctx context.Context, regionID, typeID int64) {
	app.reloadHistoryPair(ctx, marketKey{RegionID: regionID, TypeID: typeID})
}

// historyDaysFromESI is one ESI history answer as days in date order.
// A day ESI repeats is kept once, its last answer.
func historyDaysFromESI(rows []esi.MarketHistoryDay) []histDay {
	at := make(map[int32]int, len(rows))
	out := make([]histDay, 0, len(rows))
	for _, r := range rows {
		d, ok := histDate(r.Date)
		if !ok {
			continue
		}
		day := histDay{date: d, orders: int32(r.OrderCount), average: r.Average, highest: r.Highest, lowest: r.Lowest, volume: r.Volume}
		if i, seen := at[d]; seen {
			out[i] = day
			continue
		}
		at[d] = len(out)
		out = append(out, day)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].date < out[j].date })
	return out
}

// mergeHistory lays an ESI answer over the stored days: the result
// holds every day of both (an answer's day replaces a stored one), and
// changed lists the answer's days that are new or differ.
func mergeHistory(stored, answer []histDay) (merged, changed []histDay) {
	return mergeHistoryBy(stored, answer, func(a, b histDay) bool { return a == b })
}

// mergeHistoryBy is mergeHistory with its own test of an unchanged day.
func mergeHistoryBy(stored, answer []histDay, same func(a, b histDay) bool) (merged, changed []histDay) {
	merged = make([]histDay, 0, len(stored)+len(answer))
	i, j := 0, 0
	for i < len(stored) || j < len(answer) {
		switch {
		case j == len(answer) || (i < len(stored) && stored[i].date < answer[j].date):
			merged = append(merged, stored[i])
			i++
		case i == len(stored) || answer[j].date < stored[i].date:
			merged = append(merged, answer[j])
			changed = append(changed, answer[j])
			j++
		default:
			if !same(stored[i], answer[j]) {
				changed = append(changed, answer[j])
			}
			merged = append(merged, answer[j])
			i++
			j++
		}
	}
	return merged, changed
}

// historyFigures are a pair's figures worked out from its history, by
// the rules of RefreshMarketRegionStatAvgVolume.
type historyFigures struct {
	avgDailyVolume, avgDailyVolume30d float64
	sellMedian7d, sellMedian30d       float64
	iskTraded7d, avgOrders7d          float64
	avgVol7d, avgVol30d               float64
	// tradedAvg30d and tradedAvgPrev7d are unit-weighted traded
	// averages (sum of average*volume over sum of volume) over
	// [ref-29..ref] and [ref-13..ref-7]; 0 for no trades.
	tradedAvg30d, tradedAvgPrev7d float64
	holdDays                      int64
	// volatility30d is the sample standard deviation of log returns of
	// the daily traded average over [ref-29..ref], days with no trades
	// skipped, in percent; hasVolatility is false under 7 traded days
	// (schema 220).
	volatility30d float64
	hasVolatility bool
}

// figuresFromHistory works out a pair's figures from its days (date
// order) on day today. The window ends on the newest day when that is
// within the last two days, else yesterday; the sold-per-day averages
// count the days that traded in the week and month up to the newest.
func figuresFromHistory(days []histDay, today int32) historyFigures {
	var f historyFigures
	if len(days) == 0 {
		return f
	}
	maxDate := days[len(days)-1].date
	ref := historyRefDay(days, today)
	var (
		vol7Sum, vol30Sum float64
		vol7N, vol30N     int
		w7, w30           []float64
		isk30, units30    float64
		iskPrev, unitPrev float64
	)
	for _, d := range days {
		if d.date >= maxDate-6 {
			vol7Sum += float64(d.volume)
			vol7N++
		}
		if d.date >= maxDate-29 {
			vol30Sum += float64(d.volume)
			vol30N++
		}
		in7 := d.date >= ref-6 && d.date <= ref
		in30 := d.date >= ref-29 && d.date <= ref
		mid := d.average
		if d.highest > 0 && d.lowest > 0 {
			mid = 0.5 * (d.highest + d.lowest)
		}
		if in7 {
			f.iskTraded7d += float64(d.volume) * d.average
			f.avgOrders7d += float64(d.orders)
			f.avgVol7d += float64(d.volume)
			if mid > 0 {
				w7 = append(w7, mid)
			}
		}
		if d.date >= ref-13 && d.date <= ref-7 {
			iskPrev += float64(d.volume) * d.average
			unitPrev += float64(d.volume)
		}
		if in30 {
			isk30 += float64(d.volume) * d.average
			units30 += float64(d.volume)
			f.avgVol30d += float64(d.volume)
			if mid > 0 {
				w30 = append(w30, mid)
			}
		}
	}
	if vol7N > 0 {
		f.avgDailyVolume = vol7Sum / float64(vol7N)
	}
	if vol30N > 0 {
		f.avgDailyVolume30d = vol30Sum / float64(vol30N)
	}
	if units30 > 0 {
		f.tradedAvg30d = isk30 / units30
	}
	if unitPrev > 0 {
		f.tradedAvgPrev7d = iskPrev / unitPrev
	}
	f.iskTraded7d /= 7
	f.avgOrders7d /= 7
	f.avgVol7d /= 7
	f.avgVol30d /= 30
	f.sellMedian7d = percentileCont50(w7)
	f.sellMedian30d = percentileCont50(w30)
	f.volatility30d, f.hasVolatility = tradedVolatility(days, ref)
	// Hold days: of the last 7, the traded days whose average sits past
	// the midpoint of MA30 and MA7 on MA7's side (the stored MA trend).
	m7, m30 := tradedAvg7d(f.iskTraded7d, f.avgVol7d), f.tradedAvg30d
	if m7 > 0 && m30 > 0 && m7 != m30 {
		midTarget := m30 + 0.5*(m7-m30)
		for _, d := range days {
			if d.date < ref-6 || d.date > ref {
				continue
			}
			dm := d.average
			if d.volume <= 0 || dm <= 0 {
				continue
			}
			if (m7 > m30 && dm >= midTarget) || (m7 < m30 && dm <= midTarget) {
				f.holdDays++
			}
		}
	}
	return f
}

// tradedVolatility is the sample standard deviation of log returns of
// the daily traded average over [ref-29..ref], in percent, skipping days
// with no trades; ok is false under 7 traded days. days is oldest first.
// RefreshMarketRegionStatAvgVolume(s) compute the same in SQL.
func tradedVolatility(days []histDay, ref int32) (float64, bool) {
	var rets []float64
	traded := 0
	prev := 0.0
	for _, d := range days {
		if d.date < ref-29 || d.date > ref || d.volume <= 0 || d.average <= 0 {
			continue
		}
		traded++
		if prev > 0 {
			rets = append(rets, math.Log(d.average/prev))
		}
		prev = d.average
	}
	if traded < 7 || len(rets) < 2 {
		return 0, false
	}
	mean := 0.0
	for _, r := range rets {
		mean += r
	}
	mean /= float64(len(rets))
	ss := 0.0
	for _, r := range rets {
		ss += (r - mean) * (r - mean)
	}
	return math.Sqrt(ss/float64(len(rets)-1)) * 100, true
}

// historyRefDay is the day the traded windows end on: the newest
// recorded day when it is at most two days old, else yesterday. days
// is non-empty and date-ascending.
func historyRefDay(days []histDay, today int32) int32 {
	if maxDate := days[len(days)-1].date; maxDate >= today-2 && maxDate <= today {
		return maxDate
	}
	return today - 1
}

// tradedBand30d is the P10 and P90 (nearest rank) of the daily average
// traded prices over the 30 days figuresFromHistory's 30-day figures
// cover, days with trades only: the range a traded typical anchor
// expects. 0, 0 with no trade in the window.
func tradedBand30d(days []histDay, today int32) [2]float64 {
	if len(days) == 0 {
		return [2]float64{}
	}
	ref := historyRefDay(days, today)
	var avgs []float64
	for _, d := range days {
		if d.date >= ref-29 && d.date <= ref && d.average > 0 {
			avgs = append(avgs, d.average)
		}
	}
	if len(avgs) == 0 {
		return [2]float64{}
	}
	sort.Float64s(avgs)
	return [2]float64{pricePercentileNR(avgs, 10), pricePercentileNR(avgs, 90)}
}

// percentileCont50 is PostgreSQL's PERCENTILE_CONT(0.5): the middle
// value, or the mean of the two middle values; 0 for none.
func percentileCont50(vals []float64) float64 {
	if len(vals) == 0 {
		return 0
	}
	sort.Float64s(vals)
	pos := 0.5 * float64(len(vals)-1)
	lo := int(pos)
	if lo+1 >= len(vals) {
		return vals[lo]
	}
	frac := pos - float64(lo)
	return vals[lo] + frac*(vals[lo+1]-vals[lo])
}

// tradedAvg7d is the 7-day average price paid from a stats row's
// stored figures: ISK traded per day over units traded per day, both
// over the same 7 days. 0 for no trades.
func tradedAvg7d(iskTraded7d, avgVol7d float64) float64 {
	if avgVol7d <= 0 {
		return 0
	}
	return iskTraded7d / avgVol7d
}

// paidAveragesFromStat is the item page's "Average price paid" from
// a stats row's stored traded figures.
func paidAveragesFromStat(st db.MarketRegionStat) markethistory.PaidAverages {
	return markethistory.PaidAverages{
		Avg7: tradedAvg7d(st.IskTraded7d, st.AvgVol7d), Avg30: st.TradedAvg30d, PrevAvg7: st.TradedAvgPrev7d,
		ISKPerDay7: st.IskTraded7d, TradesPerDay7: st.AvgOrders7d,
	}
}

// paidAveragesFromRows works the same figures out from history rows
// (date order) by figuresFromHistory's rules, for an item with no
// stats row (no open orders) whose history the page already read.
func paidAveragesFromRows(rows []db.MarketHistory, today int32) markethistory.PaidAverages {
	days := make([]histDay, 0, len(rows))
	for _, r := range rows {
		if d, ok := histDate(r.Date); ok {
			days = append(days, histDay{date: d, orders: int32(r.OrderCount), average: r.Average, highest: r.Highest, lowest: r.Lowest, volume: r.Volume})
		}
	}
	f := figuresFromHistory(days, today)
	return markethistory.PaidAverages{
		Avg7: tradedAvg7d(f.iskTraded7d, f.avgVol7d), Avg30: f.tradedAvg30d, PrevAvg7: f.tradedAvgPrev7d,
		ISKPerDay7: f.iskTraded7d, TradesPerDay7: f.avgOrders7d,
	}
}

// paidAverages is an item's "Average price paid" in one region: the
// stats row's stored figures, else the history rows the page read.
func (app *Application) paidAverages(ctx context.Context, regionID, typeID int64, rows []db.MarketHistory) markethistory.PaidAverages {
	st, err := app.queries.GetMarketRegionStat(ctx, db.GetMarketRegionStatParams{RegionID: regionID, TypeID: typeID})
	if err == nil {
		return paidAveragesFromStat(db.MarketRegionStat(st))
	}
	if !errors.Is(err, pgx.ErrNoRows) {
		logging.Errorf("market: stats row for type %d in region %d: %v", typeID, regionID, err)
	}
	return paidAveragesFromRows(rows, histToday(time.Now()))
}

// historyWriteTick is how often the history writer stores what landed
// when nothing starts it sooner.
const historyWriteTick = 5 * time.Second

// historyWriteChunk is the most pairs one write transaction carries.
const historyWriteChunk = 2000

// runHistoryWriter stores what landed in the in-memory history until
// ctx ends; the last write at shutdown is Close's (writeHistoryMem).
func (app *Application) runHistoryWriter(ctx context.Context) {
	m := app.histMem
	tick := time.NewTicker(historyWriteTick)
	defer tick.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-tick.C:
		case <-m.wake:
		}
		if _, err := app.writeHistoryMem(ctx); err != nil && ctx.Err() == nil {
			logging.Errorf("market history: write landed history: %v", err)
		}
	}
}

// writeHistoryMem writes what landed in memory and the table does not
// have: nothing at all when the written version is the landed one (one
// comparison), else only the changed days, figures and read times of
// the pairs that changed, a region (and at most a chunk of pairs) per
// transaction, so a chunk lands whole or not at all. A failed chunk goes back to be written
// again; its pairs stay unread in the table meanwhile, so a crash
// leaves them due and the next start reads them again.
func (app *Application) writeHistoryMem(ctx context.Context) (pairs int, err error) {
	m := app.histMem
	if m == nil {
		return 0, nil
	}
	m.writeMu.Lock()
	defer m.writeMu.Unlock()
	m.mu.Lock()
	if m.version == m.written {
		m.mu.Unlock()
		return 0, nil
	}
	taken, at := m.unwritten, m.version
	m.unwritten = map[marketKey]*histUnwritten{}
	m.mu.Unlock()

	// One region at a time, under the lock that region's sweep store
	// holds, so the two never update the same stats rows at once (and
	// never deadlock); a chunk of pairs per transaction.
	byRegion := map[int64][]marketKey{}
	for k := range taken {
		byRegion[k.RegionID] = append(byRegion[k.RegionID], k)
	}
	regions := make([]int64, 0, len(byRegion))
	for r := range byRegion {
		regions = append(regions, r)
	}
	sort.Slice(regions, func(i, j int) bool { return regions[i] < regions[j] })
	cutoff := historyCutoff(time.Now())
	written := 0
	for ri, region := range regions {
		keys := byRegion[region]
		for start := 0; start < len(keys); start += historyWriteChunk {
			chunk := keys[start:min(start+historyWriteChunk, len(keys))]
			lock := app.regionStatLock(region)
			lock.Lock()
			err := app.writeHistoryChunk(ctx, chunk, taken, cutoff)
			lock.Unlock()
			if err != nil {
				rest := append([]marketKey(nil), keys[start:]...)
				for _, r := range regions[ri+1:] {
					rest = append(rest, byRegion[r]...)
				}
				m.giveBack(rest, taken)
				return written, err
			}
			written += len(chunk)
		}
	}
	m.mu.Lock()
	if at > m.written {
		m.written = at
	}
	m.mu.Unlock()
	return written, nil
}

// writeHistoryChunk writes some pairs' landed changes in one
// transaction: their days, their figures, their Layer 2 history anchors,
// and their fetch states.
func (app *Application) writeHistoryChunk(ctx context.Context, keys []marketKey, taken map[marketKey]*histUnwritten, cutoff int32) error {
	var (
		rows    db.UpsertMarketHistoryRowsParams
		figs    db.SetMarketRegionStatHistoryFiguresParams
		states  db.UpsertMarketFetchStatesParams
		anchors []pricing.HistoryAnchor
	)
	var regionID int64
	for _, k := range keys {
		regionID = k.RegionID
		u := taken[k]
		for _, d := range daysFrom(u.days, cutoff) {
			rows.RegionIds = append(rows.RegionIds, k.RegionID)
			rows.TypeIds = append(rows.TypeIds, k.TypeID)
			rows.Dates = append(rows.Dates, histDateString(d.date))
			rows.Averages = append(rows.Averages, d.average)
			rows.Highests = append(rows.Highests, d.highest)
			rows.Lowests = append(rows.Lowests, d.lowest)
			rows.Volumes = append(rows.Volumes, d.volume)
			rows.OrderCounts = append(rows.OrderCounts, int64(d.orders))
		}
		f := u.figures
		figs.RegionIds = append(figs.RegionIds, k.RegionID)
		figs.TypeIds = append(figs.TypeIds, k.TypeID)
		figs.AvgDailyVolumes = append(figs.AvgDailyVolumes, f.avgDailyVolume)
		figs.AvgDailyVolumes30d = append(figs.AvgDailyVolumes30d, f.avgDailyVolume30d)
		figs.SellMedians7d = append(figs.SellMedians7d, f.sellMedian7d)
		figs.SellMedians30d = append(figs.SellMedians30d, f.sellMedian30d)
		figs.HoldDays = append(figs.HoldDays, f.holdDays)
		figs.IskTraded7d = append(figs.IskTraded7d, f.iskTraded7d)
		figs.AvgOrders7d = append(figs.AvgOrders7d, f.avgOrders7d)
		figs.AvgVols7d = append(figs.AvgVols7d, f.avgVol7d)
		figs.AvgVols30d = append(figs.AvgVols30d, f.avgVol30d)
		figs.TradedAvgs30d = append(figs.TradedAvgs30d, f.tradedAvg30d)
		figs.TradedAvgsPrev7d = append(figs.TradedAvgsPrev7d, f.tradedAvgPrev7d)
		figs.TradedAvgs7d = append(figs.TradedAvgs7d, tradedAvg7d(f.iskTraded7d, f.avgVol7d))
		figs.Volatilities30d = append(figs.Volatilities30d, f.volatility30d)
		figs.HasVolatilities = append(figs.HasVolatilities, f.hasVolatility)
		if u.anchor != nil {
			anchors = append(anchors, *u.anchor)
		}
		if !u.readAt.IsZero() { // a built pair (Universe, Trade hubs) was not read
			states.Kinds = append(states.Kinds, marketFetchKind("history", k))
			states.States = append(states.States, fetchStateOK)
			states.Details = append(states.Details, "")
			states.AttemptedAts = append(states.AttemptedAts, u.readAt)
		}
	}
	figs.OnlyChanged = true
	tx, err := app.pool.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx) //nolint:errcheck // a no-op after Commit
	qtx := app.queries.WithTx(tx)
	if len(rows.Dates) > 0 {
		if err := qtx.UpsertMarketHistoryRows(ctx, rows); err != nil {
			return err
		}
	}
	if _, err := qtx.SetMarketRegionStatHistoryFigures(ctx, figs); err != nil {
		return err
	}
	if len(anchors) > 0 {
		if err := upsertHistoryAnchorsTx(ctx, qtx, regionID, anchors, time.Now().UTC()); err != nil {
			return err
		}
	}
	if len(states.Kinds) > 0 {
		if err := qtx.UpsertMarketFetchStates(ctx, states); err != nil {
			return err
		}
	}
	return tx.Commit(ctx)
}

// giveBack returns unwritten changes a failed write took, under any
// that landed since (a later answer's day and figures win).
func (m *historyMem) giveBack(keys []marketKey, taken map[marketKey]*histUnwritten) {
	m.mu.Lock()
	defer m.mu.Unlock()
	for _, k := range keys {
		old := taken[k]
		cur := m.unwritten[k]
		if cur == nil {
			m.unwritten[k] = old
			continue
		}
		cur.days, _ = mergeHistory(old.days, cur.days)
	}
}

// writeHistoryBeforeTableReads writes what landed in memory before a
// refresh that reads history or its figures from the table.
func (app *Application) writeHistoryBeforeTableReads(ctx context.Context) {
	if _, err := app.writeHistoryMem(ctx); err != nil && ctx.Err() == nil {
		logging.Errorf("market history: write before a table read: %v", err)
	}
}

// setRegionHistoryFigures sets the figures from market history of a
// region's items (scope; empty means every item) inside the region's
// sweep transaction: worked out from the in-memory history when it is
// on, else by RefreshMarketRegionStatAvgVolumes from the table.
func (app *Application) setRegionHistoryFigures(ctx context.Context, qtx *db.Queries, regionID int64, scope []int64, now time.Time) error {
	if !app.historyMemOn() {
		_, err := qtx.RefreshMarketRegionStatAvgVolumes(ctx, db.RefreshMarketRegionStatAvgVolumesParams{RegionID: regionID, TypeIds: scope})
		return err
	}
	figs := app.histMem.regionFigures(regionID, scope, histToday(now))
	if len(figs.RegionIds) == 0 {
		return nil
	}
	_, err := qtx.SetMarketRegionStatHistoryFigures(ctx, figs)
	return err
}

// setLocalCustomPlans plans each statement of a transaction for its
// own arguments. A query with an optional type list (empty means all)
// otherwise runs a cached generic plan that reads the whole region.
const setLocalCustomPlans = "SET LOCAL plan_cache_mode = force_custom_plan"

// setLocalSortMem lets one transaction's large reads sort and hash in
// memory: the search index builds and the abyssal calibration corpus
// sort tens of megabytes of rows, which at the server's 4 MB work_mem
// spilled to temp files on every run (100+ GB a week).
const setLocalSortMem = "SET LOCAL work_mem = '128MB'"

// refreshAvgVolumesFromTable sets the figures from market history of a
// region's items (empty means every item) from the table, outside a
// sweep: in its own transaction, with its own statement ceiling.
func (app *Application) refreshAvgVolumesFromTable(ctx context.Context, regionID int64, typeIDs []int64) (int64, error) {
	tx, err := app.pool.Begin(ctx)
	if err != nil {
		return 0, err
	}
	defer tx.Rollback(ctx)
	for _, set := range []string{"SET LOCAL statement_timeout = '120s'", setLocalCustomPlans} {
		if _, err := tx.Exec(ctx, set); err != nil {
			return 0, err
		}
	}
	n, err := app.queries.WithTx(tx).RefreshMarketRegionStatAvgVolumes(ctx, db.RefreshMarketRegionStatAvgVolumesParams{RegionID: regionID, TypeIds: typeIDs})
	if err != nil {
		return 0, err
	}
	return n, tx.Commit(ctx)
}

// regionFigures works out the figures of a region's items that have
// history (scope; empty means every one), as one write's columns.
func (m *historyMem) regionFigures(regionID int64, scope []int64, today int32) db.SetMarketRegionStatHistoryFiguresParams {
	var p db.SetMarketRegionStatHistoryFiguresParams
	add := func(typeID int64, days []histDay) {
		if len(days) == 0 {
			return
		}
		f := figuresFromHistory(days, today)
		p.RegionIds = append(p.RegionIds, regionID)
		p.TypeIds = append(p.TypeIds, typeID)
		p.AvgDailyVolumes = append(p.AvgDailyVolumes, f.avgDailyVolume)
		p.AvgDailyVolumes30d = append(p.AvgDailyVolumes30d, f.avgDailyVolume30d)
		p.SellMedians7d = append(p.SellMedians7d, f.sellMedian7d)
		p.SellMedians30d = append(p.SellMedians30d, f.sellMedian30d)
		p.HoldDays = append(p.HoldDays, f.holdDays)
		p.IskTraded7d = append(p.IskTraded7d, f.iskTraded7d)
		p.AvgOrders7d = append(p.AvgOrders7d, f.avgOrders7d)
		p.AvgVols7d = append(p.AvgVols7d, f.avgVol7d)
		p.AvgVols30d = append(p.AvgVols30d, f.avgVol30d)
		p.TradedAvgs30d = append(p.TradedAvgs30d, f.tradedAvg30d)
		p.TradedAvgsPrev7d = append(p.TradedAvgsPrev7d, f.tradedAvgPrev7d)
		p.TradedAvgs7d = append(p.TradedAvgs7d, tradedAvg7d(f.iskTraded7d, f.avgVol7d))
		p.Volatilities30d = append(p.Volatilities30d, f.volatility30d)
		p.HasVolatilities = append(p.HasVolatilities, f.hasVolatility)
	}
	m.mu.RLock()
	defer m.mu.RUnlock()
	if len(scope) > 0 {
		for _, t := range scope {
			add(t, m.series[marketKey{RegionID: regionID, TypeID: t}])
		}
		return p
	}
	for k, days := range m.series {
		if k.RegionID == regionID {
			add(k.TypeID, days)
		}
	}
	return p
}

// regionStatLock is the lock a region's stats rows take for a
// multi-row write: the region's sweep store and the history writer
// each hold it for their transaction.
func (app *Application) regionStatLock(regionID int64) *sync.Mutex {
	l, _ := app.regionStatLocks.LoadOrStore(regionID, &sync.Mutex{})
	return l.(*sync.Mutex)
}

// historyRead is one pair's history read: ESI's answer, or the error.
type historyRead struct {
	key  marketKey
	rows []esi.MarketHistoryDay
	err  error
}

// storeHistoryReads stores a window of history reads. Errors are
// recorded per pair as before. With the in-memory history on, the
// answers land in memory and are written later (storeHistoryMem);
// without it each pair takes the per-read SQL path.
func (app *Application) storeHistoryReads(ctx context.Context, reads []historyRead) (landed []marketKey, limited bool) {
	var ok []historyRead
	var limitedCount int
	var firstLimited string
	for _, r := range reads {
		if r.err == nil {
			ok = append(ok, r)
			continue
		}
		kind := marketFetchKind("history", r.key)
		if errors.Is(r.err, esi.ErrErrorLimit) {
			if limitedCount == 0 {
				firstLimited = kind
			}
			limitedCount++
			limited = true
			continue
		}
		logging.Errorf("worker: market history: fetch %s: %v", kind, r.err)
		app.recordMarketFetch(ctx, kind, marketFetchFailureState(r.err), r.err.Error())
		if historyTypeRefused(r.err) {
			app.markHistoryUntradable(ctx, r.key.TypeID, r.err.Error())
		}
	}
	if limitedCount > 0 {
		logging.Warnf("worker: market history: ESI limit hit on %d/%d pair(s) (first %s); pacing", limitedCount, len(reads), firstLimited)
	}
	if len(ok) == 0 {
		return nil, limited
	}
	if !app.historyMemOn() {
		for _, r := range ok {
			if app.storeHistorySQL(ctx, r) {
				landed = append(landed, r.key)
			}
		}
		return landed, limited
	}
	return app.storeHistoryMem(ok), limited
}

// storeHistorySQL is one pair's store without the in-memory history
// (a low-RAM install, or while the load runs): its days, then its
// figures from the table.
func (app *Application) storeHistorySQL(ctx context.Context, r historyRead) bool {
	kind := marketFetchKind("history", r.key)
	if p := historyDaysParams(r.key, r.rows); len(p.Dates) > 0 {
		if err := app.queries.UpsertMarketHistoryDays(ctx, p); err != nil {
			logging.Errorf("worker: market history: store %s (%d days): %v", kind, len(r.rows), err)
			return false
		}
		// Incrementally recompute Layer 2 HistoryAnchor for this dirty pair
		// right from the fetched ESI history bars (zero extra DB scan).
		now := time.Now().UTC()
		if a, ok := pricing.ComputeHistoryAnchor(int32(r.key.RegionID), int32(r.key.TypeID), esiHistoryToPricingBars(r.rows), now); ok {
			if err := upsertHistoryAnchorsTx(ctx, app.queries, r.key.RegionID, []pricing.HistoryAnchor{a}, now); err != nil {
				logging.Errorf("worker: market history: anchor %s: %v", kind, err)
			}
			if app.anchorStore != nil && app.isIndexedPricingRegion(r.key.RegionID) {
				app.anchorStore.put(a, true)
			}
		}
		// Memory catches up: now, or once its load ends.
		app.reloadHistoryPair(ctx, r.key)
	}
	// The region stat's sold-per-day figure follows the new history at
	// once rather than at the region's next sweep, so a route waiting
	// on it (the tradefinder's pending list) ranks in right away.
	if err := app.queries.RefreshMarketRegionStatAvgVolume(ctx, db.RefreshMarketRegionStatAvgVolumeParams{
		RegionID: r.key.RegionID, TypeID: r.key.TypeID,
	}); err != nil {
		logging.Errorf("worker: market history: refresh sold-per-day for %s: %v", kind, err)
	}
	app.recordMarketFetch(ctx, kind, fetchStateOK, "")
	return true
}

// storeHistoryMem is storeHistoryReads with the in-memory history on:
// each answer lands in memory (its days, its figures, its read time)
// and the lane goes on; the history writer (runHistoryWriter) stores
// what landed.
func (app *Application) storeHistoryMem(reads []historyRead) []marketKey {
	m := app.histMem
	now := time.Now().UTC()
	cutoff := historyCutoff(now)
	today := histToday(now)
	landed := make([]marketKey, 0, len(reads))
	for _, r := range reads {
		merged, changed := mergeHistory(daysFrom(m.get(r.key), cutoff), daysFrom(historyDaysFromESI(r.rows), cutoff))
		var anchorPtr *pricing.HistoryAnchor
		if a, ok := pricing.ComputeHistoryAnchor(int32(r.key.RegionID), int32(r.key.TypeID), histDaysToPricingBars(merged), now); ok {
			anchorPtr = &a
			if app.anchorStore != nil && app.isIndexedPricingRegion(r.key.RegionID) {
				app.anchorStore.put(a, true)
			}
		}
		m.land(r.key, merged, changed, figuresFromHistory(merged, today), anchorPtr, now)
		landed = append(landed, r.key)
	}
	m.nudge()
	return landed
}

// recentHistoryMem is recentHistoryRows from memory: the newest limit
// days in date order.
func (app *Application) recentHistoryMem(key marketKey, limit int) []db.MarketHistory {
	days := app.histMem.get(key)
	if limit > 0 && len(days) > limit {
		days = days[len(days)-limit:]
	}
	out := make([]db.MarketHistory, len(days))
	for i, d := range days {
		out[i] = db.MarketHistory{
			RegionID: key.RegionID, TypeID: key.TypeID, Date: histDateString(d.date),
			Average: d.average, Highest: d.highest, Lowest: d.lowest, Volume: d.volume, OrderCount: int64(d.orders),
		}
	}
	return out
}

// pruneMarketHistory drops history days older than the kept window
// from the table, region by region, and from memory: once a UTC day,
// from the history lane.
func (app *Application) pruneMarketHistory(ctx context.Context, now time.Time) {
	day := histToday(now)
	if app.historyPrunedOn.Load() == day {
		return
	}
	ids, err := app.queries.ListMarketHistoryRegionIDs(ctx)
	if err != nil {
		logging.Errorf("market history: prune: list regions: %v", err)
		return
	}
	cutoff := historyCutoff(now)
	before := histDateString(cutoff)
	var dropped int64
	for _, id := range ids {
		if ctx.Err() != nil {
			return
		}
		n, err := app.queries.PruneMarketHistoryRegion(ctx, db.PruneMarketHistoryRegionParams{RegionID: id, Before: before})
		if err != nil {
			logging.Errorf("market history: prune region %d: %v", id, err)
			return
		}
		dropped += n
	}
	if app.histMem != nil {
		app.histMem.trim(cutoff)
		// Outside the hubs, memory holds only what the lane still
		// refreshes, so a crawl of every region cannot pile up.
		if keys, _, err := app.collectHistoryCandidates(ctx); err == nil {
			keep := make(map[marketKey]bool, len(keys))
			for _, k := range keys {
				keep[k] = true
			}
			if n := app.histMem.evictUnwanted(keep); n > 0 {
				logging.Infof("market history: released %d pairs outside the hubs that nothing asks for from memory", n)
			}
		} else {
			logging.Warnf("market history: release unwanted pairs: %v", err)
		}
	}
	app.historyPrunedOn.Store(day)
	if dropped > 0 {
		logging.Infof("market history: dropped %d rows (one item, one region, one date each) dated before %s", dropped, before)
	}
}

// aggregateHistoryMem builds a made-up region's history in memory for
// types from since on, from its members' days, by the rules of
// RefreshAggregateHistory: per item and day the volumes and order
// counts summed, the volume-weighted average (the plain mean when no
// volume), the highest high and the lowest low. The built days land
// like a read (without a read time, so no fetch state is written) and
// the writer stores the ones that changed. A built day differing from
// the stored one only past the twelfth significant digit (the order
// sums run in) is unchanged.
func (app *Application) aggregateHistoryMem(id int64, members, types []int64, since int32, now time.Time) {
	m := app.histMem
	members = append([]int64(nil), members...)
	sort.Slice(members, func(i, j int) bool { return members[i] < members[j] })
	today := histToday(now)
	type acc struct {
		volume, orders int64
		avgVol, avgSum float64
		n              int
		hi, lo         float64
	}
	for _, typeID := range types {
		byDate := map[int32]*acc{}
		for _, r := range members {
			for _, d := range daysFrom(m.get(marketKey{RegionID: r, TypeID: typeID}), since) {
				a := byDate[d.date]
				if a == nil {
					a = &acc{hi: d.highest, lo: d.lowest}
					byDate[d.date] = a
				}
				a.volume += d.volume
				a.orders += int64(d.orders)
				a.avgVol += d.average * float64(d.volume)
				a.avgSum += d.average
				a.n++
				a.hi = max(a.hi, d.highest)
				a.lo = min(a.lo, d.lowest)
			}
		}
		if len(byDate) == 0 {
			continue
		}
		built := make([]histDay, 0, len(byDate))
		for date, a := range byDate {
			avg := a.avgSum / float64(a.n)
			if a.volume > 0 {
				avg = a.avgVol / float64(a.volume)
			}
			built = append(built, histDay{date: date, orders: int32(a.orders), average: avg, highest: a.hi, lowest: a.lo, volume: a.volume})
		}
		sort.Slice(built, func(i, j int) bool { return built[i].date < built[j].date })
		key := marketKey{RegionID: id, TypeID: typeID}
		merged, changed := mergeHistoryBy(daysFrom(m.get(key), historyCutoff(now)), built, histDayNear)
		var anchorPtr *pricing.HistoryAnchor
		if a, ok := pricing.ComputeHistoryAnchor(int32(key.RegionID), int32(key.TypeID), histDaysToPricingBars(merged), now); ok {
			anchorPtr = &a
			if app.anchorStore != nil && app.isIndexedPricingRegion(key.RegionID) {
				app.anchorStore.put(a, true)
			}
		}
		// Landed even with no changed day: the figures move with today.
		m.land(key, merged, changed, figuresFromHistory(merged, today), anchorPtr, time.Time{})
	}
	m.nudge()
}

// histDayNear reports two days equal but for float rounding.
func histDayNear(a, b histDay) bool {
	near := func(x, y float64) bool {
		return math.Abs(x-y) <= 1e-12*math.Max(1, math.Max(math.Abs(x), math.Abs(y)))
	}
	return a.date == b.date && a.orders == b.orders && a.volume == b.volume &&
		near(a.average, b.average) && near(a.highest, b.highest) && near(a.lowest, b.lowest)
}

// avgDailyVolumeMem is ListMarketAvgDailyVolumesForTypes from memory:
// each item's mean recorded daily volume over the seven calendar days
// ending on its newest recorded day; an item with no history has none.
func (m *historyMem) avgDailyVolumes(regionID int64, types []int64) map[int64]float64 {
	out := make(map[int64]float64, len(types))
	for _, t := range types {
		days := m.get(marketKey{RegionID: regionID, TypeID: t})
		if len(days) == 0 {
			continue
		}
		from := days[len(days)-1].date - 6
		var sum float64
		n := 0
		for _, d := range daysFrom(days, from) {
			sum += float64(d.volume)
			n++
		}
		out[t] = sum / float64(n)
	}
	return out
}

// liquidCore is ListLiquidCoreTypes from memory: a region's items by
// ISK traded (volume times average) over the eight dates ending on the
// region's newest recorded date, most first, at most limit.
func (m *historyMem) liquidCore(regionID int64, limit int) []int64 {
	m.mu.RLock()
	var newest int32
	for k, days := range m.series {
		if k.RegionID == regionID && len(days) > 0 && days[len(days)-1].date > newest {
			newest = days[len(days)-1].date
		}
	}
	type ranked struct {
		typeID int64
		isk    float64
	}
	var all []ranked
	for k, days := range m.series {
		if k.RegionID != regionID {
			continue
		}
		in := daysFrom(days, newest-7)
		if len(in) == 0 {
			continue
		}
		var isk float64
		for _, d := range in {
			isk += float64(d.volume) * d.average
		}
		all = append(all, ranked{k.TypeID, isk})
	}
	m.mu.RUnlock()
	sort.Slice(all, func(i, j int) bool {
		if all[i].isk != all[j].isk {
			return all[i].isk > all[j].isk
		}
		return all[i].typeID < all[j].typeID
	})
	if len(all) > limit {
		all = all[:limit]
	}
	out := make([]int64, len(all))
	for i, r := range all {
		out[i] = r.typeID
	}
	return out
}
