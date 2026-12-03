package pricing

import (
	"math"
	"sort"
	"strconv"
)

const (
	// MaxPlayerOrderDuration is EVE's maximum player order duration in days.
	// Orders longer than 90 days (e.g. 365 days) are NPC-seeded stock.
	MaxPlayerOrderDuration int32 = 90

	// TargetDepthFraction anchors Layer 1 target fill depth Q to 25% of
	// realized daily volume rather than listed book volume.
	TargetDepthFraction = 0.25
)

// SortSellsAscending sorts sell orders strictly ascending by price (tie-break
// by larger volume remain).
func SortSellsAscending(orders []Order) {
	sort.Slice(orders, func(i, j int) bool {
		if orders[i].Price != orders[j].Price {
			return orders[i].Price < orders[j].Price
		}
		return orders[i].VolumeRemain > orders[j].VolumeRemain
	})
}

// SortBuysDescending sorts buy orders strictly descending by price (tie-break
// by larger volume remain).
func SortBuysDescending(orders []Order) {
	sort.Slice(orders, func(i, j int) bool {
		if orders[i].Price != orders[j].Price {
			return orders[i].Price > orders[j].Price
		}
		return orders[i].VolumeRemain > orders[j].VolumeRemain
	})
}

// TargetFillDepth returns Q_target = max(1, ceil(0.25 * dailyVolume14d)).
func TargetFillDepth(dailyVolume14d float64) int64 {
	if dailyVolume14d <= 0 {
		return 1
	}
	q := int64(math.Ceil(TargetDepthFraction * dailyVolume14d))
	if q < 1 {
		return 1
	}
	return q
}

// IsValidBuyOrder reports whether a buy order passes pre-filter hygiene for a
// target fill depth qBuyTarget. Excludes margin-scam orders whose min_volume
// exceeds qBuyTarget (while keeping partial orders whose remaining volume has
// already dropped to <= qBuyTarget on their final transaction).
func IsValidBuyOrder(o Order, qBuyTarget int64) bool {
	if o.Price <= 0 || o.VolumeRemain <= 0 {
		return false
	}
	if o.MinVolume <= 1 {
		return true
	}
	effMin := o.MinVolume
	if o.VolumeRemain < effMin {
		effMin = o.VolumeRemain
	}
	return effMin <= qBuyTarget
}

// FilterBuyOrders returns the subset of buys passing margin-scam hygiene for
// qBuyTarget, preserving input order.
func FilterBuyOrders(buys []Order, qBuyTarget int64) []Order {
	if len(buys) == 0 {
		return nil
	}
	out := make([]Order, 0, len(buys))
	for _, o := range buys {
		if IsValidBuyOrder(o, qBuyTarget) {
			out = append(out, o)
		}
	}
	return out
}

// FilterPlayerOrders excludes NPC-seeded orders (duration > 90 days) for hub
// and station leaderboard metrics.
func FilterPlayerOrders(orders []Order) []Order {
	if len(orders) == 0 {
		return nil
	}
	out := make([]Order, 0, len(orders))
	for _, o := range orders {
		if o.Duration <= MaxPlayerOrderDuration && o.Price > 0 && o.VolumeRemain > 0 {
			out = append(out, o)
		}
	}
	return out
}

// DepthMedian computes Layer 1's volume-weighted median over the first
// Q = clamp(targetQty, 1, V_book) units of a best-first sorted order slice
// (sells ascending, buys descending). Returns (median, totalValidBookVolume,
// rawBestPrice). Zero heap allocations.
func DepthMedian(sortedBestFirst []Order, targetQty int64, filterBuy bool) (median float64, totalVol int64, rawBest float64) {
	if len(sortedBestFirst) == 0 {
		return 0, 0, 0
	}
	if targetQty < 1 {
		targetQty = 1
	}
	for _, o := range sortedBestFirst {
		if o.Price <= 0 || o.VolumeRemain <= 0 {
			continue
		}
		if filterBuy && !IsValidBuyOrder(o, targetQty) {
			continue
		}
		if rawBest == 0 {
			rawBest = o.Price
		}
		totalVol += o.VolumeRemain
	}
	if totalVol == 0 {
		return 0, 0, 0
	}
	q := targetQty
	if q > totalVol {
		q = totalVol
	}
	// Median unit positions (1-indexed):
	// odd q:  unit (q+1)/2
	// even q: average of unit q/2 and unit q/2 + 1
	loPos := (q + 1) / 2
	hiPos := q/2 + 1
	if q%2 == 1 {
		hiPos = loPos
	}

	var cum int64
	var loPrice, hiPrice float64
	for _, o := range sortedBestFirst {
		if o.Price <= 0 || o.VolumeRemain <= 0 {
			continue
		}
		if filterBuy && !IsValidBuyOrder(o, targetQty) {
			continue
		}
		cum += o.VolumeRemain
		if loPrice == 0 && cum >= loPos {
			loPrice = o.Price
		}
		if cum >= hiPos {
			hiPrice = o.Price
			break
		}
	}
	return (loPrice + hiPrice) / 2.0, totalVol, rawBest
}

// BuyOrderReaches reports whether a buy order's ESI range reaches target.
// Empty or unknown range counts as reaching. A zero target disables the check.
func BuyOrderReaches(o Order, target BuyTarget) bool {
	if target.StationID == 0 && target.SystemID == 0 {
		return true
	}
	switch o.Range {
	case "", "region":
		return true
	case "station":
		if target.StationID == 0 {
			return true
		}
		return o.LocationID == target.StationID
	case "solarsystem":
		if target.SystemID != 0 && o.SystemID != 0 {
			return o.SystemID == target.SystemID
		}
		if target.StationID != 0 && o.LocationID != 0 {
			return o.LocationID == target.StationID
		}
		return true
	default:
		n, err := strconv.Atoi(o.Range)
		if err != nil || n <= 0 {
			return true
		}
		if target.SystemID != 0 && o.SystemID == target.SystemID {
			return true
		}
		if target.StationID != 0 && o.LocationID == target.StationID {
			return true
		}
		if target.SystemID != 0 && o.SystemID != 0 && target.JumpsFrom != nil {
			d, ok := target.JumpsFrom(o.SystemID)
			return ok && d <= n
		}
		return true
	}
}

// InHubScope reports whether a trader at the hub t can use order o.
// A sell order counts when it sits in one of t.Systems (or at
// t.StationID when its system is unknown). A buy order counts when it
// sits in one of t.Systems or its range reaches the hub station
// (BuyOrderReaches). A t with no Systems, StationID or SystemID counts
// every order.
func InHubScope(o Order, isBuy bool, t BuyTarget) bool {
	if len(t.Systems) == 0 && t.StationID == 0 && t.SystemID == 0 {
		return true
	}
	if len(t.Systems) > 0 && o.SystemID != 0 && t.Systems[o.SystemID] {
		return true
	}
	if !isBuy {
		if len(t.Systems) == 0 {
			return true
		}
		return o.SystemID == 0 && t.StationID != 0 && o.LocationID == t.StationID
	}
	if t.StationID == 0 && t.SystemID == 0 {
		return false
	}
	return BuyOrderReaches(o, t)
}

// HubSide returns the orders of one best-first side that a trader at
// the hub t can use, in the same order.
func HubSide(sortedBestFirst []Order, isBuy bool, t BuyTarget) []Order {
	if len(sortedBestFirst) == 0 {
		return nil
	}
	out := make([]Order, 0, len(sortedBestFirst))
	for _, o := range sortedBestFirst {
		if o.Price > 0 && o.VolumeRemain > 0 && InHubScope(o, isBuy, t) {
			out = append(out, o)
		}
	}
	return out
}

// NearDepth counts the units and orders within nearOrderBandPct of best
// on one best-first side: at or under best*(1+band) for sells, at or
// over best*(1-band) for buys. Buy orders failing margin-scam hygiene
// for qTarget do not count.
func NearDepth(sortedBestFirst []Order, best float64, isBuy bool, qTarget int64) (units int64, orders int) {
	if best <= 0 {
		return 0, 0
	}
	limit := best * (1 + nearOrderBandPct)
	if isBuy {
		limit = best * (1 - nearOrderBandPct)
	}
	for _, o := range sortedBestFirst {
		if o.Price <= 0 || o.VolumeRemain <= 0 {
			continue
		}
		if isBuy && !IsValidBuyOrder(o, qTarget) {
			continue
		}
		if (!isBuy && o.Price > limit) || (isBuy && o.Price < limit) {
			break
		}
		units += o.VolumeRemain
		orders++
	}
	return units, orders
}

// WalkBook walks qty units against a best-first sorted order slice:
//   - side == "sell": buys from sell orders (sorted price-ascending),
//     skipping sell orders outside the optional BuyTarget's hub scope.
//   - side == "buy":  sells into buy orders (sorted price-descending),
//     skipping buy orders the optional BuyTarget's hub cannot use
//     (InHubScope) or whose effective min_volume exceeds remaining qty.
//
// SlippagePct is always non-negative: worsening relative to BestUnitPrice.
func WalkBook(sortedBestFirst []Order, side string, qty int64, targets ...BuyTarget) BookWalkResult {
	if qty <= 0 {
		return BookWalkResult{}
	}
	var target BuyTarget
	if len(targets) > 0 {
		target = targets[0]
	}
	res := BookWalkResult{
		RequestedQty: qty,
		UnfilledQty:  qty,
	}
	isBuy := side == "buy"
	rem := qty
	for _, o := range sortedBestFirst {
		if rem <= 0 {
			break
		}
		if o.Price <= 0 || o.VolumeRemain <= 0 {
			continue
		}
		if !isBuy && !InHubScope(o, false, target) {
			continue
		}
		if isBuy {
			if !InHubScope(o, true, target) {
				continue
			}
			if o.MinVolume > 1 {
				effMin := o.MinVolume
				if o.VolumeRemain < effMin {
					effMin = o.VolumeRemain
				}
				if rem < effMin {
					continue
				}
			}
		}
		take := rem
		if o.VolumeRemain < take {
			take = o.VolumeRemain
		}
		if res.FilledQty == 0 {
			res.BestUnitPrice = o.Price
		}
		res.WorstUnitPrice = o.Price
		res.TotalISK += float64(take) * o.Price
		res.FilledQty += take
		res.OrdersUsed++
		rem -= take
	}
	res.UnfilledQty = qty - res.FilledQty
	if res.FilledQty > 0 {
		res.AvgUnitPrice = res.TotalISK / float64(res.FilledQty)
		if res.BestUnitPrice > 0 {
			if isBuy {
				res.SlippagePct = math.Max(0, (res.BestUnitPrice-res.AvgUnitPrice)/res.BestUnitPrice)
			} else {
				res.SlippagePct = math.Max(0, (res.AvgUnitPrice-res.BestUnitPrice)/res.BestUnitPrice)
			}
		}
	}
	return res
}

// WalkBookWithFallback runs WalkBook and values any UnfilledQty consistently
// so callers like Build Planner Cost Summary and Buy List always match:
//   - sell side: unfilled units price at max(WorstUnitPrice, fallbackUnit)
//     (or fallbackUnit when book is empty).
//   - buy side: unfilled units price at min(WorstUnitPrice, fallbackUnit)
//     when both are positive, else fallbackUnit.
//
// Returns the raw BookWalkResult plus the total ISK for all RequestedQty units
// (0 if nothing could be filled and fallbackUnit <= 0).
func WalkBookWithFallback(sortedBestFirst []Order, side string, qty int64, fallbackUnit float64, targets ...BuyTarget) (BookWalkResult, float64) {
	w := WalkBook(sortedBestFirst, side, qty, targets...)
	if qty <= 0 {
		return w, 0
	}
	if w.UnfilledQty == 0 {
		return w, w.TotalISK
	}
	var tailUnit float64
	if side == "buy" {
		switch {
		case w.WorstUnitPrice > 0 && fallbackUnit > 0:
			tailUnit = math.Min(w.WorstUnitPrice, fallbackUnit)
		case fallbackUnit > 0:
			tailUnit = fallbackUnit
		default:
			tailUnit = w.WorstUnitPrice
		}
	} else {
		switch {
		case w.WorstUnitPrice > 0 && fallbackUnit > 0:
			tailUnit = math.Max(w.WorstUnitPrice, fallbackUnit)
		case w.WorstUnitPrice > 0:
			tailUnit = w.WorstUnitPrice
		default:
			tailUnit = fallbackUnit
		}
	}
	if tailUnit <= 0 {
		return w, w.TotalISK
	}
	return w, w.TotalISK + float64(w.UnfilledQty)*tailUnit
}
