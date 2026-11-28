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
// stays in the table only. History keeps the daily stat rows' window
// (marketDailyKeepDays): older days are never stored from an answer,
// and pruneMarketHistory drops them from the table and memory daily.

import (
	"context"
	"errors"
	"sort"
	"sync"
	"sync/atomic"
	"time"

	db "evesynapse/internal/db/sqlc"
	"evesynapse/internal/esi"
	"evesynapse/internal/logging"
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
}

func newHistoryMem() *historyMem {
	return &historyMem{series: map[marketKey][]histDay{}, pending: map[marketKey]bool{}}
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

func (m *historyMem) set(key marketKey, days []histDay) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if len(days) == 0 {
		delete(m.series, key)
		return
	}
	m.series[key] = days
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
	defer m.mu.Unlock()
	m.failed = true
	m.pending = nil
	m.series = map[marketKey][]histDay{}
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

// loadHistoryMem reads every real region's stored history into memory,
// then the pairs written while it ran. It runs once, before the
// history lane's first pass; pages read the table until it is done.
func (app *Application) loadHistoryMem(ctx context.Context) error {
	m := app.histMem
	if m == nil || m.ready.Load() {
		return nil
	}
	start := time.Now()
	rows, err := app.pool.Query(ctx, `SELECT region_id, type_id, date, average, highest, lowest, volume, order_count
		FROM market_history WHERE region_id NOT IN ($1, $2) AND date >= $3 ORDER BY region_id, type_id, date`,
		marketUniverseRegion, marketHubsRegion, histDateString(historyCutoff(time.Now())))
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
	m.set(key, days)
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
			if stored[i] != answer[j] {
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
	holdDays                          int64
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
	ref := today - 1
	if maxDate >= today-2 && maxDate <= today {
		ref = maxDate
	}
	var (
		vol7Sum, vol30Sum float64
		vol7N, vol30N     int
		w7, w30           []float64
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
		if in7 {
			f.iskTraded7d += float64(d.volume) * d.average
			f.avgOrders7d += float64(d.orders)
			f.avgVol7d += float64(d.volume)
			if d.average > 0 {
				w7 = append(w7, d.average)
			}
		}
		if in30 {
			f.avgVol30d += float64(d.volume)
			if d.average > 0 {
				w30 = append(w30, d.average)
			}
		}
	}
	if vol7N > 0 {
		f.avgDailyVolume = vol7Sum / float64(vol7N)
	}
	if vol30N > 0 {
		f.avgDailyVolume30d = vol30Sum / float64(vol30N)
	}
	f.iskTraded7d /= 7
	f.avgOrders7d /= 7
	f.avgVol7d /= 7
	f.avgVol30d /= 30
	f.sellMedian7d = percentileCont50(w7)
	f.sellMedian30d = percentileCont50(w30)
	m7, m30 := f.sellMedian7d, f.sellMedian30d
	if m7 > 0 && m30 > 0 && m7 != m30 {
		mid := m30 + 0.5*(m7-m30)
		for _, d := range days {
			if d.date < ref-6 || d.date > ref || d.average <= 0 {
				continue
			}
			if (m7 > m30 && d.average >= mid) || (m7 < m30 && d.average <= mid) {
				f.holdDays++
			}
		}
	}
	return f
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

// historyRead is one pair's history read: ESI's answer, or the error.
type historyRead struct {
	key  marketKey
	rows []esi.MarketHistoryDay
	err  error
}

// storeHistoryReads stores a window of history reads. Errors are
// recorded per pair as before. With the in-memory history on, the
// answers are compared against it and the window writes three
// statements in all: the new and changed days, the pairs' figures and
// their fetch states; memory takes the new days once the table has
// them. Without it each pair takes the per-read SQL path.
func (app *Application) storeHistoryReads(ctx context.Context, reads []historyRead) (landed []marketKey, limited bool) {
	var ok []historyRead
	for _, r := range reads {
		if r.err == nil {
			ok = append(ok, r)
			continue
		}
		kind := marketFetchKind("history", r.key)
		if errors.Is(r.err, esi.ErrErrorLimit) {
			logging.Warnf("worker: market history: ESI error limit hit fetching %s; backing off", kind)
			limited = true
			continue
		}
		logging.Errorf("worker: market history: fetch %s: %v", kind, r.err)
		app.recordMarketFetch(ctx, kind, marketFetchFailureState(r.err), r.err.Error())
		if historyTypeRefused(r.err) {
			app.markHistoryUntradable(ctx, r.key.TypeID, r.err.Error())
		}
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
	return app.storeHistoryMem(ctx, ok), limited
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

// storeHistoryMem is storeHistoryReads with the in-memory history on.
func (app *Application) storeHistoryMem(ctx context.Context, reads []historyRead) []marketKey {
	m := app.histMem
	cutoff := historyCutoff(time.Now())
	merged := make([][]histDay, len(reads))
	var rows db.UpsertMarketHistoryRowsParams
	for i, r := range reads {
		var changed []histDay
		merged[i], changed = mergeHistory(daysFrom(m.get(r.key), cutoff), daysFrom(historyDaysFromESI(r.rows), cutoff))
		for _, d := range changed {
			rows.RegionIds = append(rows.RegionIds, r.key.RegionID)
			rows.TypeIds = append(rows.TypeIds, r.key.TypeID)
			rows.Dates = append(rows.Dates, histDateString(d.date))
			rows.Averages = append(rows.Averages, d.average)
			rows.Highests = append(rows.Highests, d.highest)
			rows.Lowests = append(rows.Lowests, d.lowest)
			rows.Volumes = append(rows.Volumes, d.volume)
			rows.OrderCounts = append(rows.OrderCounts, int64(d.orders))
		}
	}
	if len(rows.Dates) > 0 {
		if err := app.queries.UpsertMarketHistoryRows(ctx, rows); err != nil {
			logging.Errorf("worker: market history: store %d days of %d pairs: %v", len(rows.Dates), len(reads), err)
			return nil
		}
	}
	today := histToday(time.Now())
	now := time.Now().UTC()
	var (
		figs   db.SetMarketRegionStatHistoryFiguresParams
		states db.UpsertMarketFetchStatesParams
		landed = make([]marketKey, 0, len(reads))
	)
	for i, r := range reads {
		m.set(r.key, merged[i])
		f := figuresFromHistory(merged[i], today)
		figs.RegionIds = append(figs.RegionIds, r.key.RegionID)
		figs.TypeIds = append(figs.TypeIds, r.key.TypeID)
		figs.AvgDailyVolumes = append(figs.AvgDailyVolumes, f.avgDailyVolume)
		figs.AvgDailyVolumes30d = append(figs.AvgDailyVolumes30d, f.avgDailyVolume30d)
		figs.SellMedians7d = append(figs.SellMedians7d, f.sellMedian7d)
		figs.SellMedians30d = append(figs.SellMedians30d, f.sellMedian30d)
		figs.HoldDays = append(figs.HoldDays, f.holdDays)
		figs.IskTraded7d = append(figs.IskTraded7d, f.iskTraded7d)
		figs.AvgOrders7d = append(figs.AvgOrders7d, f.avgOrders7d)
		figs.AvgVols7d = append(figs.AvgVols7d, f.avgVol7d)
		figs.AvgVols30d = append(figs.AvgVols30d, f.avgVol30d)
		states.Kinds = append(states.Kinds, marketFetchKind("history", r.key))
		states.States = append(states.States, fetchStateOK)
		states.Details = append(states.Details, "")
		states.AttemptedAts = append(states.AttemptedAts, now)
		landed = append(landed, r.key)
	}
	if err := app.queries.SetMarketRegionStatHistoryFigures(ctx, figs); err != nil {
		logging.Errorf("worker: market history: figures for %d pairs: %v", len(reads), err)
	}
	if err := app.queries.UpsertMarketFetchStates(ctx, states); err != nil {
		logging.Errorf("worker: market history: fetch states for %d pairs: %v", len(reads), err)
	}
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
	}
	app.historyPrunedOn.Store(day)
	if dropped > 0 {
		logging.Infof("market history: dropped %d rows (one item, one region, one date each) dated before %s", dropped, before)
	}
}
