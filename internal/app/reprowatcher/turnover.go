package reprowatcher

// turnover.go owns the stored regional market-history reads for the
// Repro Watcher:
//
//   - inputHistory filters quoted (input item, source region) rows by
//     optional trading floors and, when the raw side selects a
//     historical quote, returns surviving pairs' volume-weighted
//     average price (VWAP = sum(volume * average) / sum(volume)).
//     Thresholds are strict: turnover > MinTurnover and/or units >
//     MinUnits per FilterMode. A non-nil pointer (even 0) enables a
//     floor; nil disables it. Missing history or a missing selected
//     average removes the row with a note, never a zero-fill.
//
//   - outputHistory returns The Forge's VWAP for each requested output
//     material over the previous N complete UTC days.
//
// All reads are one batched exact (region, type) pair query over the
// primary-key date slice, with FILTER aggregates for the filter window
// and the raw-quote window, so distinct windows still scan each pair
// once. No ESI call is made, and disabled modes touch no query.

import (
	"context"
	"fmt"
	"math"
	"slices"
	"time"

	db "evesynapse/internal/db/sqlc"
)

const (
	// defaultFilterDays is the fallback lookback when FilterDays is
	// absent or outside the supported 1/7/30-day choices.
	defaultFilterDays = 7
	// historyPairChunk bounds one exact-pair history read's arrays.
	historyPairChunk = 500
)

// tradingFilterOn reports whether either minimum trading floor is on.
// A nil pointer is off; an explicit zero is enabled.
func (s settings) tradingFilterOn() bool {
	return s.MinTurnover != nil || s.MinUnits != nil
}

// effectiveFilterDays picks 1, 7 or 30 complete UTC days, defaulting
// to 7 for a missing or unrecognised value.
func effectiveFilterDays(days int) int {
	if validFilterDays(days) {
		return days
	}
	return defaultFilterDays
}

// historyWindow returns the inclusive YYYY-MM-DD bounds of the
// previous N complete UTC days ending yesterday: [today-N, today-1].
// Today's partial UTC day is never included.
func historyWindow(now time.Time, days int) (from, to string) {
	if days <= 0 {
		days = defaultFilterDays
	}
	now = now.UTC()
	today := time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, time.UTC)
	to = today.AddDate(0, 0, -1).Format(time.DateOnly)
	from = today.AddDate(0, 0, -days).Format(time.DateOnly)
	return from, to
}

// tradingTotal is one (region, type) pair's stored history totals for
// a window. Turnover estimates sum(volume * average), not fill-order
// ISK; Days is the number of stored history rows backing it.
type tradingTotal struct {
	Turnover float64
	Units    int64
	Days     int64
}

// vwap is the volume-weighted average price over the stored days.
// Zero volume or a non-positive/non-finite average is missing.
func (t tradingTotal) vwap() (float64, bool) {
	if t.Units <= 0 {
		return 0, false
	}
	avg := t.Turnover / float64(t.Units)
	if math.IsNaN(avg) || math.IsInf(avg, 0) || avg <= 0 {
		return 0, false
	}
	return avg, true
}

// passesTradingFloors reports whether a pair survives the enabled
// strict floors. FilterMode "or" keeps a pair passing either floor;
// the default "and" needs both. A missing pair never passes.
func (s settings) passesTradingFloors(t tradingTotal, found bool) bool {
	if !s.tradingFilterOn() {
		return true
	}
	if !found {
		return false
	}
	checks, passed := 0, 0
	if s.MinTurnover != nil {
		checks++
		if t.Turnover > *s.MinTurnover {
			passed++
		}
	}
	if s.MinUnits != nil {
		checks++
		if t.Units > *s.MinUnits {
			passed++
		}
	}
	if s.FilterMode == filterModeOr {
		return passed > 0
	}
	return passed == checks
}

// historyPairTotals holds one exact pair's aggregates for the filter
// window and the raw-quote window returned by the single history read.
type historyPairTotals struct {
	Filter tradingTotal
	Raw    tradingTotal
}

func sortedBookKeys(raws map[bookKey]*rawBests) []bookKey {
	keys := make([]bookKey, 0, len(raws))
	for key := range raws {
		keys = append(keys, key)
	}
	slices.SortFunc(keys, func(a, b bookKey) int {
		switch {
		case a.region < b.region:
			return -1
		case a.region > b.region:
			return 1
		case a.typeID < b.typeID:
			return -1
		case a.typeID > b.typeID:
			return 1
		default:
			return 0
		}
	})
	return keys
}

// fetchHistoryTotals runs one exact-pair history aggregate for all
// keys and both windows. Keys are sent as parallel region/type arrays
// in bounded chunks. Both windows end on the same UTC date.
func (p *page) fetchHistoryTotals(ctx context.Context, keys []bookKey,
	filterFrom, rawFrom, to string) (map[bookKey]historyPairTotals, error) {
	out := make(map[bookKey]historyPairTotals, len(keys))
	for start := 0; start < len(keys); start += historyPairChunk {
		end := min(start+historyPairChunk, len(keys))
		chunk := keys[start:end]
		regionIDs := make([]int64, len(chunk))
		typeIDs := make([]int64, len(chunk))
		for i, key := range chunk {
			regionIDs[i] = key.region
			typeIDs[i] = key.typeID
		}
		rows, err := p.queries.ListReproWatcherHistoryTotals(ctx, db.ListReproWatcherHistoryTotalsParams{
			RegionIds:  regionIDs,
			TypeIds:    typeIDs,
			StartDate:  min(filterFrom, rawFrom),
			ShortStart: max(filterFrom, rawFrom),
			EndDate:    to,
		})
		if err != nil {
			return nil, err
		}
		for _, r := range rows {
			full := tradingTotal{Turnover: r.Turnover, Units: r.Units, Days: r.Days}
			short := tradingTotal{Turnover: r.ShortTurnover, Units: r.ShortUnits, Days: r.ShortDays}
			pair := historyPairTotals{Filter: full, Raw: short}
			if rawFrom < filterFrom {
				pair.Filter, pair.Raw = short, full
			}
			out[bookKey{region: r.RegionID, typeID: r.TypeID}] = pair
		}
	}
	return out, nil
}

// inputHistory filters raws in place and, when the raw side selects a
// historical quote window, returns the surviving pairs' raw VWAPs.
// Threshold totals use the FilterDays window; the VWAP uses
// quoteDays(s.RawSide). Both windows share one exact-pair query. With
// both floors off and the raw side on the live book, it returns
// immediately without touching the database.
func (p *page) inputHistory(ctx context.Context, s settings, raws map[bookKey]*rawBests, out *runOutcome) (map[bookKey]float64, error) {
	filterOn := s.tradingFilterOn()
	rawDays := quoteDays(s.RawSide)
	if len(raws) == 0 || (!filterOn && rawDays == 0) {
		return nil, nil
	}
	keys := sortedBookKeys(raws)
	now := time.Now()
	filterDays := effectiveFilterDays(s.FilterDays)
	filterFrom, filterTo := historyWindow(now, filterDays)
	rawFrom := filterFrom
	if rawDays > 0 {
		rawFrom, _ = historyWindow(now, rawDays)
		if !filterOn {
			filterFrom = rawFrom
		}
	}
	totals, err := p.fetchHistoryTotals(ctx, keys, filterFrom, rawFrom, filterTo)
	if err != nil {
		return nil, err
	}
	return applyInputHistory(s, raws, keys, totals, now, out), nil
}

// applyInputHistory is the pure half of inputHistory: it mutates raws
// for the configured floors and selected raw VWAP, fills brief notes
// on out, and returns surviving keys' historical raw VWAPs (nil when
// the raw side is not historical).
func applyInputHistory(s settings, raws map[bookKey]*rawBests, keys []bookKey,
	totals map[bookKey]historyPairTotals, now time.Time, out *runOutcome) map[bookKey]float64 {
	filterOn := s.tradingFilterOn()
	rawDays := quoteDays(s.RawSide)
	filterDays := effectiveFilterDays(s.FilterDays)

	var rawVWAP map[bookKey]float64
	if rawDays > 0 {
		rawVWAP = make(map[bookKey]float64, len(keys))
	}
	total := len(keys)
	missingFilter, missingAvg := 0, 0
	filterFound, rawFound := 0, 0
	filterLeast := int64(filterDays)
	rawLeast := int64(rawDays)

	for _, key := range keys {
		pair, known := totals[key]
		if filterOn {
			found := known && pair.Filter.Days > 0
			if !found {
				delete(raws, key)
				missingFilter++
				continue
			}
			filterFound++
			if pair.Filter.Days < filterLeast {
				filterLeast = pair.Filter.Days
			}
			if !s.passesTradingFloors(pair.Filter, found) {
				delete(raws, key)
				continue
			}
		}
		if rawDays > 0 {
			avg, ok := pair.Raw.vwap()
			if !known || pair.Raw.Days == 0 || !ok {
				delete(raws, key)
				missingAvg++
				continue
			}
			rawFound++
			if pair.Raw.Days < rawLeast {
				rawLeast = pair.Raw.Days
			}
			rawVWAP[key] = avg
		}
	}

	if out == nil {
		return rawVWAP
	}
	if missingFilter > 0 {
		from, to := historyWindow(now, filterDays)
		out.Notes = append(out.Notes, fmt.Sprintf(
			"Trading-total filter: no stored history for %d of %d item-region rows in the previous %d complete UTC days (%s to %s UTC); excluded.",
			missingFilter, total, filterDays, from, to))
	}
	if filterOn && filterFound > 0 && filterLeast < int64(filterDays) {
		from, to := historyWindow(now, filterDays)
		out.Notes = append(out.Notes, fmt.Sprintf(
			"Trading-total filter: history covers fewer than %d complete UTC days for some rows (least: %d of %d; %s to %s UTC); missing days count as zero.",
			filterDays, filterLeast, filterDays, from, to))
	}
	if missingAvg > 0 {
		from, to := historyWindow(now, rawDays)
		out.Notes = append(out.Notes, fmt.Sprintf(
			"Historical input average: no positive stored average for %d of %d item-region rows in the previous %d complete UTC days (%s to %s UTC); excluded.",
			missingAvg, total, rawDays, from, to))
	}
	sameWindow := filterOn && rawDays > 0 && filterDays == rawDays
	if rawDays > 0 && rawFound > 0 && rawLeast < int64(rawDays) && !sameWindow {
		from, to := historyWindow(now, rawDays)
		out.Notes = append(out.Notes, fmt.Sprintf(
			"Historical input average: history covers fewer than %d complete UTC days for some rows (least: %d of %d; %s to %s UTC); stored days only.",
			rawDays, rawLeast, rawDays, from, to))
	}
	if len(raws) == 0 {
		out.Notes = append(out.Notes, "No source rows remain after the trading-history filters.")
	}
	return rawVWAP
}

// outputHistory returns The Forge's volume-weighted average price for
// each requested output material over the previous N complete UTC
// days. days <= 0 or no materials is disabled and touches no query;
// materials without a positive stored average are absent from the map.
func (p *page) outputHistory(ctx context.Context, days int, materials []int64) (map[int64]float64, error) {
	if days <= 0 || len(materials) == 0 {
		return nil, nil
	}
	ids := sortedUnique(materials)
	keys := make([]bookKey, 0, len(ids))
	for _, id := range ids {
		keys = append(keys, bookKey{region: defaultRegion, typeID: id})
	}
	from, to := historyWindow(time.Now(), days)
	totals, err := p.fetchHistoryTotals(ctx, keys, from, from, to)
	if err != nil {
		return nil, err
	}
	out := make(map[int64]float64, len(totals))
	for key, pair := range totals {
		if avg, ok := pair.Filter.vwap(); ok {
			out[key.typeID] = avg
		}
	}
	return out, nil
}
