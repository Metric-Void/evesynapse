package pricing

import (
	"math"
	"sort"
	"time"
)

const (
	// HistoryWindowActiveDays is the number of most recent active trading
	// days used to compute Layer 2 anchors.
	HistoryWindowActiveDays = 14

	// HistoryHalfLifeDays controls the exponential decay for Layer 2
	// weighted medians (5-7 day target band).
	HistoryHalfLifeDays = 6.0

	// MadConsistencyFactor scales raw MAD to normal-equivalent sigma.
	MadConsistencyFactor = 1.4826

	// MinLogSigma is the minimum log-space scale used for Layer 2
	// Winsorization and Layer 3 z-score damping (8% log-sigma floor).
	MinLogSigma = 0.08

	// WinsorizeZ caps single-day log-price spikes at +/- 3 sigma.
	WinsorizeZ = 3.0

	// oneSidedCrashRun is how many consecutive one-sided active days
	// trigger the crash/breakout escape hatch so HSell/HBuy never freeze
	// on a genuine regime shift.
	oneSidedCrashRun = 3

	// recentAgreeLogTol is the max log distance between the last 2 active
	// bars for them to count as a corroborated 2-day move (~12%).
	recentAgreeLogTol = 0.12
)

type weightedVal struct {
	v float64
	w float64
}

// ComputeHistoryAnchor computes the Layer 2 side-separated historical anchor
// from ESI daily history bars for one (region, type) pair.
// Bars may be in any order; only the last 14 active bars (volume > 0,
// highest > 0, lowest > 0) are used.
func ComputeHistoryAnchor(regionID, typeID int32, bars []HistoryBar, now time.Time) (HistoryAnchor, bool) {
	active := filterAndSortActiveBars(bars)
	if len(active) == 0 {
		return HistoryAnchor{}, false
	}
	// A single active day with at most one order (e.g. a lone fat-finger dump
	// on an Alliance Tournament ship or Titan) is an uncorroborated anecdote
	// and must not anchor future prices.
	if len(active) == 1 && active[0].OrderCount <= 1 {
		return HistoryAnchor{}, false
	}
	if len(active) > HistoryWindowActiveDays {
		active = active[len(active)-HistoryWindowActiveDays:]
	}
	return computeAnchorFromWindow(regionID, typeID, active, now), true
}

// ComputeRollingDailySeries computes a historical series of DailyPricePoint
// rows from warmed ESI history bars for one-time market_item_price_daily
// cold-start backfill. Each active bar emits one row using the trailing 14
// active bars ending on that date.
func ComputeRollingDailySeries(regionID, typeID int32, bars []HistoryBar) []DailyPricePoint {
	active := filterAndSortActiveBars(bars)
	if len(active) == 0 {
		return nil
	}
	out := make([]DailyPricePoint, 0, len(active))
	for i := range active {
		start := i + 1 - HistoryWindowActiveDays
		if start < 0 {
			start = 0
		}
		window := active[start : i+1]
		barDate := truncateUTC(active[i].Date)
		a := computeAnchorFromWindow(regionID, typeID, window, barDate.Add(12*time.Hour))
		out = append(out, DailyPricePoint{
			PriceDate:   barDate,
			RegionID:    regionID,
			TypeID:      typeID,
			Buy:         a.HBuy,
			Sell:        a.HSell,
			Mark:        backfillMark(a, active[i]),
			HMid:        a.HMid,
			FlowAlpha:   a.FlowAlpha,
			DailyVolume: a.DailyVolume14d,
			Confidence:  ConfidenceFallback,
			Source:      SourceHistoryBackfill,
		})
	}
	return out
}

// backfillMark is a past day's Mark with the same lean ComputeItemPrice
// applies, so the daily series has no step where live rows take over. The
// day has no book, so its own range (Highest over Lowest) stands in for the
// spread and where its average sat in that range for the trade position.
func backfillMark(a HistoryAnchor, day HistoryBar) float64 {
	if a.HMid <= 0 || a.HBuy <= 0 || a.HSell <= a.HBuy || day.Highest <= day.Lowest {
		return a.HMid
	}
	dayPos := (day.Average - day.Lowest) / (day.Highest - day.Lowest)
	pos := markLeanPos(dayPos, day.Highest, day.Lowest)
	return clamp(a.HMid+(pos-0.5)*(a.HSell-a.HBuy), a.HBuy, a.HSell)
}

func filterAndSortActiveBars(bars []HistoryBar) []HistoryBar {
	if len(bars) == 0 {
		return nil
	}
	sorted := true
	active := make([]HistoryBar, 0, len(bars))
	var prev time.Time
	for _, b := range bars {
		if b.Volume <= 0 || b.Highest <= 0 || b.Lowest <= 0 || b.Average <= 0 {
			continue
		}
		if b.Lowest > b.Highest {
			b.Lowest, b.Highest = b.Highest, b.Lowest
		}
		b.Date = truncateUTC(b.Date)
		if len(active) > 0 && b.Date.Before(prev) {
			sorted = false
		}
		prev = b.Date
		active = append(active, b)
	}
	if !sorted {
		sort.Slice(active, func(i, j int) bool { return active[i].Date.Before(active[j].Date) })
	}
	return active
}

func computeAnchorFromWindow(regionID, typeID int32, active []HistoryBar, now time.Time) HistoryAnchor {
	lastBar := active[len(active)-1]
	lastDate := lastBar.Date

	// Pass 1: Bootstrap initial running HBuy / HSell from two-sided days so
	// even an early single-trade dump classifies accurately.
	var twoSidedHighs, twoSidedLows []float64
	for _, b := range active {
		if b.OrderCount > 1 && b.Highest > b.Lowest {
			twoSidedHighs = append(twoSidedHighs, b.Highest)
			twoSidedLows = append(twoSidedLows, b.Lowest)
		}
	}
	var runHSell, runHBuy float64
	hasTwoSided := len(twoSidedHighs) > 0
	if hasTwoSided {
		runHSell = sliceMedian(twoSidedHighs)
		runHBuy = sliceMedian(twoSidedLows)
	}
	hasSpread := hasTwoSided && runHSell > runHBuy*1.05

	// Pass 2: Walk oldest to newest, classifying flat and narrow multi-order
	// one-sided days so buy-dumps never drag HSell down (with a 3-day crash
	// escape hatch so real regime shifts still step down).
	type sideObs struct {
		logVal float64
		weight float64
		barIdx int
	}
	sellObs := make([]sideObs, 0, len(active))
	buyObs := make([]sideObs, 0, len(active))

	decayRate := math.Ln2 / HistoryHalfLifeDays
	barWeights := make([]float64, len(active))
	for i, b := range active {
		ageDays := lastDate.Sub(b.Date).Hours() / 24.0
		if ageDays < 0 {
			ageDays = 0
		}
		barWeights[i] = math.Exp(-decayRate * ageDays)
	}

	consecLow := 0
	consecHigh := 0

	for i, b := range active {
		w := barWeights[i]
		isFlat := b.OrderCount <= 1 || b.Highest <= b.Lowest
		if isFlat {
			if !hasTwoSided {
				// All bars are flat: no spread signal exists, feed both sides.
				lv := math.Log(b.Average)
				sellObs = append(sellObs, sideObs{logVal: lv, weight: w, barIdx: i})
				buyObs = append(buyObs, sideObs{logVal: lv, weight: w, barIdx: i})
				continue
			}
			logAvg := math.Log(b.Average)
			dBuy := math.Abs(logAvg - math.Log(runHBuy))
			dSell := math.Abs(logAvg - math.Log(runHSell))
			if dBuy <= dSell {
				consecLow++
				consecHigh = 0
				buyObs = append(buyObs, sideObs{logVal: logAvg, weight: w, barIdx: i})
				if consecLow >= oneSidedCrashRun {
					sellObs = append(sellObs, sideObs{logVal: logAvg, weight: w, barIdx: i})
					runHSell = math.Exp(0.35*logAvg + 0.65*math.Log(runHSell))
					hasSpread = runHSell > runHBuy*1.05
				}
			} else {
				consecHigh++
				consecLow = 0
				sellObs = append(sellObs, sideObs{logVal: logAvg, weight: w, barIdx: i})
				if consecHigh >= oneSidedCrashRun {
					buyObs = append(buyObs, sideObs{logVal: logAvg, weight: w, barIdx: i})
					runHBuy = math.Exp(0.35*logAvg + 0.65*math.Log(runHBuy))
					hasSpread = runHSell > runHBuy*1.05
				}
			}
			continue
		}

		// Multi-order non-flat day: check if the ENTIRE intraday range sits
		// tightly around one side of an established spread (e.g., 100 players
		// dumping across 3 buy ticks with zero ask lifts).
		if hasSpread {
			daySpread := (b.Highest - b.Lowest) / b.Lowest
			refSpread := (runHSell - runHBuy) / runHBuy
			narrow := daySpread < 0.25*refSpread
			if narrow {
				logHi := math.Log(b.Highest)
				logLo := math.Log(b.Lowest)
				logRefBuy := math.Log(runHBuy)
				logRefSell := math.Log(runHSell)
				if math.Abs(logHi-logRefBuy) < math.Abs(logHi-logRefSell) {
					consecLow++
					consecHigh = 0
					buyObs = append(buyObs, sideObs{logVal: logLo, weight: w, barIdx: i})
					if consecLow >= oneSidedCrashRun {
						// Crash escape hatch: persistent low prints step HSell down.
						sellObs = append(sellObs, sideObs{logVal: logHi, weight: w, barIdx: i})
						runHSell = math.Exp(0.5*logHi + 0.5*logRefSell)
						runHBuy = math.Exp(0.35*logLo + 0.65*logRefBuy)
						hasSpread = runHSell > runHBuy*1.05
					}
					continue
				}
				if math.Abs(logLo-logRefSell) < math.Abs(logLo-logRefBuy) {
					consecHigh++
					consecLow = 0
					sellObs = append(sellObs, sideObs{logVal: logHi, weight: w, barIdx: i})
					if consecHigh >= oneSidedCrashRun {
						buyObs = append(buyObs, sideObs{logVal: logLo, weight: w, barIdx: i})
						runHBuy = math.Exp(0.5*logLo + 0.5*logRefBuy)
						runHSell = math.Exp(0.35*logHi + 0.65*logRefSell)
						hasSpread = runHSell > runHBuy*1.05
					}
					continue
				}
			}
		}

		// Normal two-sided day: updates both sides and running anchors.
		consecLow = 0
		consecHigh = 0
		logHi := math.Log(b.Highest)
		logLo := math.Log(b.Lowest)
		sellObs = append(sellObs, sideObs{logVal: logHi, weight: w, barIdx: i})
		buyObs = append(buyObs, sideObs{logVal: logLo, weight: w, barIdx: i})
		if hasTwoSided {
			runHSell = math.Exp(0.35*logHi + 0.65*math.Log(runHSell))
			runHBuy = math.Exp(0.35*logLo + 0.65*math.Log(runHBuy))
			hasSpread = runHSell > runHBuy*1.05
		}
	}

	// Ensure neither side is empty.
	if len(sellObs) == 0 {
		sellObs = append(sellObs, buyObs...)
	}
	if len(buyObs) == 0 {
		buyObs = append(buyObs, sellObs...)
	}

	// Log-space MAD Winsorization per side.
	sellLogs := make([]float64, len(sellObs))
	for i, o := range sellObs {
		sellLogs[i] = o.logVal
	}
	buyLogs := make([]float64, len(buyObs))
	for i, o := range buyObs {
		buyLogs[i] = o.logVal
	}

	medLogSell, madLogSell := logMedianAndConsistentMAD(sellLogs)
	medLogBuy, madLogBuy := logMedianAndConsistentMAD(buyLogs)

	sellScale := math.Max(madLogSell, MinLogSigma)
	buyScale := math.Max(madLogBuy, MinLogSigma)

	trimmedSellByBar := make(map[int]float64, len(sellObs))
	sellWeighted := make([]weightedVal, len(sellObs))
	for i, o := range sellObs {
		tl := clamp(o.logVal, medLogSell-WinsorizeZ*sellScale, medLogSell+WinsorizeZ*sellScale)
		trimmedSellByBar[o.barIdx] = math.Exp(tl)
		sellWeighted[i] = weightedVal{v: tl, w: o.weight}
	}

	trimmedBuyByBar := make(map[int]float64, len(buyObs))
	buyWeighted := make([]weightedVal, len(buyObs))
	for i, o := range buyObs {
		tl := clamp(o.logVal, medLogBuy-WinsorizeZ*buyScale, medLogBuy+WinsorizeZ*buyScale)
		trimmedBuyByBar[o.barIdx] = math.Exp(tl)
		buyWeighted[i] = weightedVal{v: tl, w: o.weight}
	}

	hSell := math.Exp(weightedMedian(sellWeighted))
	hBuy := math.Exp(weightedMedian(buyWeighted))
	if hBuy > hSell {
		gm := math.Sqrt(hBuy * hSell)
		hBuy, hSell = gm, gm
	}

	// H_mid = WeightedMedian_14d((highest_trimmed + lowest_trimmed) / 2).
	midWeighted := make([]weightedVal, 0, len(active))
	for i := range active {
		hi, okHi := trimmedSellByBar[i]
		lo, okLo := trimmedBuyByBar[i]
		switch {
		case okHi && okLo:
			midWeighted = append(midWeighted, weightedVal{v: (hi + lo) / 2.0, w: barWeights[i]})
		case okHi:
			midWeighted = append(midWeighted, weightedVal{v: (hi + hBuy) / 2.0, w: barWeights[i] * 0.5})
		case okLo:
			midWeighted = append(midWeighted, weightedVal{v: (hSell + lo) / 2.0, w: barWeights[i] * 0.5})
		}
	}
	hMid := (hSell + hBuy) / 2.0
	if len(midWeighted) > 0 {
		hMid = clamp(weightedMedian(midWeighted), hBuy, hSell)
	}

	// Calendar-aware DailyVolume14d over the 14-calendar-day window ending at refDate.
	dailyVol := computeCalendarDailyVolume14d(active, now)

	// FlowAlpha on the latest active bar (metadata only); TradePos is
	// the same ratio's weighted median over the window.
	flowAlpha := computeFlowAlpha(lastBar, hBuy, hSell)
	tradePos := computeTradePos(active, barWeights)

	// Corroborated 2-day recent prints for Layer 3 repricing & crash escape hatch.
	recentHigh2d, recentLow2d := computeRecentCorroborated(active)

	updatedAt := now.UTC()
	if updatedAt.IsZero() {
		updatedAt = time.Now().UTC()
	}
	return HistoryAnchor{
		RegionID:        regionID,
		TypeID:          typeID,
		HSell:           hSell,
		HBuy:            hBuy,
		HMid:            hMid,
		MadLogSell:      madLogSell,
		MadLogBuy:       madLogBuy,
		DailyVolume14d:  dailyVol,
		FlowAlpha:       flowAlpha,
		TradePos:        tradePos,
		RecentHigh2d:    recentHigh2d,
		RecentLow2d:     recentLow2d,
		LastHistoryDate: lastDate,
		UpdatedAt:       updatedAt,
	}
}

func computeCalendarDailyVolume14d(active []HistoryBar, now time.Time) float64 {
	if len(active) == 0 {
		return 0
	}
	lastDate := active[len(active)-1].Date
	refDate := lastDate
	if !now.IsZero() {
		yesterday := truncateUTC(now).AddDate(0, 0, -1)
		if yesterday.Sub(lastDate) > 24*time.Hour {
			refDate = yesterday
		}
	}
	cutoff := refDate.AddDate(0, 0, -(HistoryWindowActiveDays - 1))
	vols := make([]float64, 0, HistoryWindowActiveDays)
	for _, b := range active {
		if !b.Date.Before(cutoff) && !b.Date.After(refDate) {
			vols = append(vols, float64(b.Volume))
		}
	}
	n := len(vols)
	if n == 0 {
		return 0
	}
	if n >= 8 {
		padded := make([]float64, HistoryWindowActiveDays)
		copy(padded, vols)
		return sliceMedian(padded)
	}
	activeMed := sliceMedian(vols)
	capVol := activeMed * 3.0
	var winsorSum float64
	for _, v := range vols {
		if v > capVol {
			winsorSum += capVol
		} else {
			winsorSum += v
		}
	}
	rate := winsorSum / float64(HistoryWindowActiveDays)
	if rate > activeMed {
		return activeMed
	}
	return rate
}

func computeFlowAlpha(last HistoryBar, hBuy, hSell float64) float64 {
	const eps = 1e-12
	if span := last.Highest - last.Lowest; span > eps {
		return clamp((last.Average-last.Lowest)/span, 0, 1)
	}
	if span := hSell - hBuy; span > eps {
		return clamp((last.Average-hBuy)/span, 0, 1)
	}
	return 0.5
}

// computeTradePos is the weighted median, over the window's multi-order
// days with a price range, of where each day's average trade sat in that
// day's range (0 at the lowest, 1 at the highest). A median over 14 days
// is not moved by a single dump or spike day. 0.5 when no day qualifies.
func computeTradePos(active []HistoryBar, weights []float64) float64 {
	ws := make([]weightedVal, 0, len(active))
	for i, b := range active {
		if b.OrderCount <= 1 || b.Highest <= b.Lowest*1.0001 {
			continue
		}
		ws = append(ws, weightedVal{v: clamp((b.Average-b.Lowest)/(b.Highest-b.Lowest), 0, 1), w: weights[i]})
	}
	if len(ws) == 0 {
		return 0.5
	}
	return weightedMedian(ws)
}

// computeRecentCorroborated returns the geometric mean of the latest 2 active
// bars' highest (and lowest) when those 2 bars are within 7 calendar days of
// each other and agree within recentAgreeLogTol (~12%). A single-day spike
// disagrees with the prior day and returns 0.
func computeRecentCorroborated(active []HistoryBar) (recentHigh, recentLow float64) {
	if len(active) < 2 {
		return 0, 0
	}
	b1 := active[len(active)-2]
	b2 := active[len(active)-1]
	if b2.Date.Sub(b1.Date) > 7*24*time.Hour {
		return 0, 0
	}
	if b1.Highest > 0 && b2.Highest > 0 && math.Abs(math.Log(b2.Highest/b1.Highest)) <= recentAgreeLogTol {
		recentHigh = math.Sqrt(b1.Highest * b2.Highest)
	}
	if b1.Lowest > 0 && b2.Lowest > 0 && math.Abs(math.Log(b2.Lowest/b1.Lowest)) <= recentAgreeLogTol {
		recentLow = math.Sqrt(b1.Lowest * b2.Lowest)
	}
	return recentHigh, recentLow
}

func logMedianAndConsistentMAD(vals []float64) (med, mad float64) {
	if len(vals) == 0 {
		return 0, 0
	}
	med = sliceMedian(vals)
	devs := make([]float64, len(vals))
	for i, v := range vals {
		devs[i] = math.Abs(v - med)
	}
	return med, MadConsistencyFactor * sliceMedian(devs)
}

func sliceMedian(vals []float64) float64 {
	n := len(vals)
	if n == 0 {
		return 0
	}
	cp := make([]float64, n)
	copy(cp, vals)
	sort.Float64s(cp)
	mid := n / 2
	if n%2 == 1 {
		return cp[mid]
	}
	return (cp[mid-1] + cp[mid]) / 2.0
}

func weightedMedian(items []weightedVal) float64 {
	n := len(items)
	if n == 0 {
		return 0
	}
	if n == 1 {
		return items[0].v
	}
	sort.Slice(items, func(i, j int) bool { return items[i].v < items[j].v })
	var total float64
	for _, it := range items {
		if it.w > 0 {
			total += it.w
		}
	}
	if total <= 0 {
		return items[n/2].v
	}
	half := total / 2.0
	var cum float64
	for i, it := range items {
		if it.w <= 0 {
			continue
		}
		cum += it.w
		if cum > half {
			return it.v
		}
		if cum == half && i+1 < n {
			return (it.v + items[i+1].v) / 2.0
		}
	}
	return items[n-1].v
}

func clamp(v, lo, hi float64) float64 {
	if v < lo {
		return lo
	}
	if v > hi {
		return hi
	}
	return v
}

func truncateUTC(t time.Time) time.Time {
	u := t.UTC()
	return time.Date(u.Year(), u.Month(), u.Day(), 0, 0, 0, 0, time.UTC)
}
