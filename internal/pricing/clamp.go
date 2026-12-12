package pricing

import (
	"math"
	"time"
)

const (
	nearOrderBandPct       = 0.05
	orderDiversityPrior    = 3.0
	cauchyScaleZ           = 3.0
	staleAnchorDays        = 30.0
	MaxAnchorCarryDays     = 90.0
	trapDivergenceFraction = 0.20
	// askSpikeFraction is how far over the history anchor (or the value
	// when there is no history) a thin best ask must sit to be a spike.
	askSpikeFraction = 0.25

	// Mark leans from the book's midpoint toward the ask when the item's
	// trades sit there (HistoryAnchor.TradePos above 0.5), once the best
	// ask sits more than markLeanFromSpread above the best bid, fully from
	// markLeanFullSpread. Tight books (minerals, most commodities) keep
	// the midpoint; wide books (hulls) stop reading low.
	markLeanFromSpread = 0.03
	markLeanFullSpread = 0.06
)

// ComputeItemPrice runs Layer 1 (volume-anchored depth median) and Layer 3
// (credibility-weighted log-space clamping) against sellsAsc (sorted
// price-ascending) and buysDesc (sorted price-descending), using anchor
// (optional region HistoryAnchor) and hubAnchor (optional hub fallback anchor
// used only when a non-hub region has no regional history and thin orders).
// hub is the region's trading scope (HubScope systems plus the hub station
// for buy-order reach); the executable prices (Ask, Bid, AskBest, BidBest)
// read only the orders it can use, and Mark is held inside that spread.
func ComputeItemPrice(
	regionID, typeID int32,
	sellsAsc, buysDesc []Order,
	anchor *HistoryAnchor,
	hubAnchor *HistoryAnchor,
	hub BuyTarget,
	now time.Time,
) (ItemPrice, bool) {
	if now.IsZero() {
		now = time.Now().UTC()
	}
	var dailyVol, hSell, hBuy, hMid, madSell, madBuy, flowAlpha float64
	var recentHigh, recentLow float64
	var anchorAgeDays float64
	var tradePos float64
	flowAlpha = 0.5
	if anchor != nil {
		if !anchor.LastHistoryDate.IsZero() {
			if d := now.UTC().Sub(anchor.LastHistoryDate).Hours() / 24.0; d > 0 {
				anchorAgeDays = d
			}
		}
		// Expired history (> 90 days since last market trade) must neither
		// carry forward onto an empty sell book nor clamp live bids/asks.
		if anchorAgeDays <= MaxAnchorCarryDays {
			dailyVol = anchor.DailyVolume14d
			hSell = anchor.HSell
			hBuy = anchor.HBuy
			hMid = anchor.HMid
			madSell = anchor.MadLogSell
			madBuy = anchor.MadLogBuy
			flowAlpha = anchor.FlowAlpha
			recentHigh = anchor.RecentHigh2d
			recentLow = anchor.RecentLow2d
			tradePos = anchor.TradePos
		}
	}

	qTarget := TargetFillDepth(dailyVol)

	pSellStar, _, rawBestSell := DepthMedian(sellsAsc, qTarget, false)
	pBuyStar, _, rawBestBuy := DepthMedian(buysDesc, qTarget, true)

	sellNear := countNearOrders(sellsAsc, pSellStar, false, qTarget)
	buyNear := countNearOrders(buysDesc, pBuyStar, true, qTarget)

	// The executable prices: the hub's own usable orders, never blended.
	hubSells := HubSide(sellsAsc, false, hub)
	hubBuys := HubSide(buysDesc, true, hub)
	ask, _, askBest := DepthMedian(hubSells, qTarget, false)
	bid, _, bidBest := DepthMedian(hubBuys, qTarget, true)
	askNearVol, askNearOrders := NearDepth(hubSells, askBest, false, qTarget)
	bidNearVol, bidNearOrders := NearDepth(hubBuys, bidBest, true, qTarget)

	// Guard thin non-hub listings that lack local history using hub anchor
	// (ignoring expired hub anchors older than MaxAnchorCarryDays).
	hubFresh := hubAnchor != nil && (hubAnchor.LastHistoryDate.IsZero() || now.UTC().Sub(hubAnchor.LastHistoryDate).Hours()/24.0 <= MaxAnchorCarryDays)
	effHSell := hSell
	effMadSell := madSell
	if effHSell <= 0 && hubFresh && hubAnchor.HSell > 0 && sellNear < 3 {
		effHSell = hubAnchor.HSell
		effMadSell = hubAnchor.MadLogSell
	}
	effHBuy := hBuy
	effMadBuy := madBuy
	if effHBuy <= 0 && hubFresh && hubAnchor.HBuy > 0 && buyNear < 3 {
		effHBuy = hubAnchor.HBuy
		effMadBuy = hubAnchor.MadLogBuy
	}

	sell, sellTrust := clampSide(pSellStar, effHSell, effMadSell, sellNear, recentHigh, anchorAgeDays, true)
	buy, buyTrust := clampSide(pBuyStar, effHBuy, effMadBuy, buyNear, recentLow, anchorAgeDays, false)

	if sell <= 0 && buy <= 0 {
		return ItemPrice{}, false
	}

	// Enforce Buy <= Sell invariant, reconciling around H_mid when inverted.
	if buy > 0 && sell > 0 && buy > sell {
		mid := hMid
		if mid <= 0 {
			mid = 0.5 * (buy + sell)
		}
		buy = math.Min(buy, mid)
		sell = math.Max(sell, mid)
		if buy > sell {
			buy, sell = mid, mid
		}
	}

	// Fair Mark: the book and history midpoint clamped inside [Buy, Sell],
	// leaning toward where the item trades on a wide book (markLeanPos).
	// A buy-only book with zero sell orders and zero traded history (e.g.
	// lowball troll bids on Titans, Supercarriers, or AT ships) NEVER
	// manufactures a Fair Mark; it reports Buy only (Mark = 0, Sell = 0).
	var mark float64
	switch {
	case buy > 0 && sell > 0:
		if hMid > 0 {
			// pos 0.5 is the midpoint of the book and of history; a wide
			// book whose trades clear near the ask leans both toward it.
			leanSell, leanBuy := rawBestSell, rawBestBuy
			if leanSell <= leanBuy {
				// A crossed region book (a ranged bid above an
				// out-of-hub ask) says nothing about the spread
				// traders face; the hub station's own book does.
				leanSell, leanBuy = hubBestPrices(regionID, sellsAsc, buysDesc)
			}
			pos := markLeanPos(tradePos, leanSell, leanBuy)
			bookAt := buy + pos*(sell-buy)
			histAt := hMid + (pos-0.5)*(hSell-hBuy)
			mark = clamp(0.5*bookAt+0.5*histAt, buy, sell)
		} else if buy >= 0.25*sell {
			mark = 0.5 * (buy + sell)
		} else {
			// No traded history and >75% bid-ask spread: do not let a lowball
			// bid drag Fair Mark down toward the floor.
			mark = sell
		}
	case sell > 0:
		if hMid > 0 && hMid < sell {
			mark = 0.5*sell + 0.5*hMid
		} else {
			mark = sell
		}
	default:
		if hMid > 0 {
			mark = 0.5*buy + 0.5*hMid
		}
	}

	markUnconstrained := mark

	// Worth never sits above what the item can be bought for at the hub
	// or below what it sells for there right now.
	mark = ClampMarkToBook(mark, bidBest, askBest)

	conf := deriveConfidence(sellTrust, buyTrust, sellNear, buyNear, dailyVol, anchorAgeDays)

	out := ItemPrice{
		RegionID:          regionID,
		TypeID:            typeID,
		BuyRef:            buy,
		SellRef:           sell,
		Mark:              mark,
		MarkUnconstrained: markUnconstrained,
		RawBestBuy:        rawBestBuy,
		RawBestSell:       rawBestSell,
		AskBest:           askBest,
		BidBest:           bidBest,
		Ask:               ask,
		Bid:               bid,
		AskNearVol:        askNearVol,
		BidNearVol:        bidNearVol,
		AskNearOrders:     askNearOrders,
		BidNearOrders:     bidNearOrders,
		HSell:             hSell,
		HBuy:              hBuy,
		HMid:              hMid,
		FlowAlpha:         flowAlpha,
		SellTrust:         sellTrust,
		BuyTrust:          buyTrust,
		SellNearOrders:    sellNear,
		BuyNearOrders:     buyNear,
		DailyVolume14d:    dailyVol,
		Confidence:        conf,
		Source:            SourceRegionMicrostructure,
		Evidence:          EvidenceOrderBook,
		UpdatedAt:         now.UTC(),
		Seeded:            bestSellSeeded(sellsAsc),
	}
	out.NoMarket = NoRealMarket(out)
	return out, true
}

// ClampMarkToBook holds a Mark inside the live hub spread: never above
// the best sell order (the item can be bought for that) and never below
// the best usable buy order (it sells for that now). A zero Mark stays
// zero (a buy-only book of troll bids never manufactures a value), a
// missing side sets no bound, and a crossed book (a ranged bid above
// the ask, gone within a sweep) sets none either.
func ClampMarkToBook(mark, bidBest, askBest float64) float64 {
	if mark <= 0 {
		return mark
	}
	if bidBest > 0 && askBest > 0 && bidBest >= askBest {
		return mark
	}
	if askBest > 0 && mark > askBest {
		mark = askBest
	}
	if bidBest > 0 && mark < bidBest {
		mark = bidBest
	}
	return mark
}

// IsAskSpike reports whether the hub's best ask is a likely joke or
// buyout spike rather than a price: thin in sellers AND in units (fewer
// than 3 orders and fewer units than the fill target within 5% of it)
// AND far above the history anchor. A one-seller wall of thousands of
// units is never a spike.
func IsAskSpike(p ItemPrice) bool {
	if p.AskBest <= 0 || p.Seeded {
		return false
	}
	if p.AskNearOrders >= 3 || p.AskNearVol >= TargetFillDepth(p.DailyVolume14d) {
		return false
	}
	ref := p.HSell
	if ref <= 0 {
		ref = p.Mark
	}
	return ref > 0 && p.AskBest > ref*(1+askSpikeFraction)
}

// NoRealMarket is the one rule for "this item has no real market here"
// (Nate 2026-12-03): it does not trade (zero median daily volume over 14
// days) and fewer than 2 sell orders compete near the best ask. Rare hulls
// skip the market (the fee is not paid without a buyer lined up), so an
// empty or lowball book is normal for them and says nothing about value;
// the trigger is the absence of trades, never the book's shape. An NPC
// seeded price is a real market however rarely it trades. Computed at
// ingest into ItemPrice.NoMarket; the store merges, the fallback order and
// every tool read the stored flag, never their own test.
func NoRealMarket(p ItemPrice) bool {
	return !p.Seeded && p.DailyVolume14d <= 0 && p.SellNearOrders < 2
}

// bestSellSeeded reports whether the best (lowest) sell order is an NPC
// seed: NPC orders carry durations past MaxPlayerOrderDuration, which no
// player order can.
func bestSellSeeded(sellsAsc []Order) bool {
	for _, o := range sellsAsc {
		if o.Price <= 0 || o.VolumeRemain <= 0 {
			continue
		}
		return o.Duration > MaxPlayerOrderDuration
	}
	return false
}

// markLeanPos is the position in [Buy, Sell] Mark centers on: 0.5 (the
// midpoint) on a tight or one-sided book or with no trade position, the
// item's trade position on a book whose best prices sit
// markLeanFullSpread or more apart, and a linear blend between. It only
// leans up: trades clearing at the ask (hulls) move Mark toward Sell,
// while trades sold into bids (a buy-dump) leave it at the midpoint.
func markLeanPos(tradePos, rawBestSell, rawBestBuy float64) float64 {
	if tradePos <= 0.5 || tradePos > 1 || rawBestSell <= 0 || rawBestBuy <= 0 {
		return 0.5
	}
	w := clamp((rawBestSell/rawBestBuy-1-markLeanFromSpread)/(markLeanFullSpread-markLeanFromSpread), 0, 1)
	return 0.5 + w*(tradePos-0.5)
}

// hubBestPrices is the best ask and best bid listed at the region's hub
// station (HubStations), 0 when the region has no hub or the hub lists
// nothing on a side. The books arrive sorted best first.
func hubBestPrices(regionID int32, sellsAsc, buysDesc []Order) (bestSell, bestBuy float64) {
	station, ok := HubStations[int64(regionID)]
	if !ok {
		return 0, 0
	}
	for _, o := range sellsAsc {
		if o.LocationID == station && o.Price > 0 {
			bestSell = o.Price
			break
		}
	}
	for _, o := range buysDesc {
		if o.LocationID == station && o.Price > 0 {
			bestBuy = o.Price
			break
		}
	}
	return bestSell, bestBuy
}

func clampSide(pStar, hAnchor, madLog float64, nNear int, recent2d, anchorAgeDays float64, isSell bool) (price, trust float64) {
	switch {
	case pStar > 0 && hAnchor > 0:
		cOrders := float64(nNear) / (float64(nNear) + orderDiversityPrior)
		sigma := math.Max(madLog, MinLogSigma)
		effAnchor := hAnchor

		// Corroboration & crash escape hatch: when >= 3 competing orders agree
		// within ~12% of a corroborated 2-day history print, widen sigma so
		// legitimate repricing converges smoothly; on a downward crash on the
		// sell side (or upward rally on buy side), step the effective anchor
		// partway toward the corroborated 2-day print so prices never freeze.
		if nNear >= 3 && recent2d > 0 && math.Abs(math.Log(pStar/recent2d)) <= recentAgreeLogTol {
			move := math.Abs(math.Log(recent2d / hAnchor))
			if move > sigma {
				sigma = move
			}
			if (isSell && pStar < hAnchor && recent2d < hAnchor) || (!isSell && pStar > hAnchor && recent2d > hAnchor) {
				effAnchor = math.Exp(0.6*math.Log(recent2d) + 0.4*math.Log(hAnchor))
			}
		}

		// Stale history decay: if history is > 30 days old and live book has
		// real competition (>= 3 orders), relax the anchor clamp smoothly.
		if nNear >= 3 && anchorAgeDays > staleAnchorDays {
			sigma *= 1.0 + (anchorAgeDays-staleAnchorDays)/staleAnchorDays
		}

		z := math.Abs(math.Log(pStar/effAnchor)) / sigma
		cDev := 1.0 / (1.0 + (z/cauchyScaleZ)*(z/cauchyScaleZ))
		w := cOrders * cDev
		blended := math.Exp(w*math.Log(pStar) + (1.0-w)*math.Log(effAnchor))
		return blended, w

	case pStar > 0:
		// Live book without history anchor: use live depth median with half
		// trust (no historical corroboration).
		w := (float64(nNear) / (float64(nNear) + orderDiversityPrior)) * 0.5
		return pStar, w

	case hAnchor > 0:
		// History-only carry-forward when live side is empty.
		return hAnchor, 0

	default:
		return 0, 0
	}
}

func countNearOrders(orders []Order, pStar float64, filterBuy bool, qTarget int64) int {
	if pStar <= 0 || len(orders) == 0 {
		return 0
	}
	lo := pStar * (1.0 - nearOrderBandPct)
	hi := pStar * (1.0 + nearOrderBandPct)
	n := 0
	for _, o := range orders {
		if o.Price <= 0 || o.VolumeRemain <= 0 {
			continue
		}
		if filterBuy && !IsValidBuyOrder(o, qTarget) {
			continue
		}
		if o.Price >= lo && o.Price <= hi {
			n++
		}
	}
	return n
}

func deriveConfidence(sellTrust, buyTrust float64, sellNear, buyNear int, dailyVol, anchorAgeDays float64) string {
	if anchorAgeDays > 90 && sellNear < 3 && buyNear < 3 {
		return ConfidenceLow
	}
	if sellTrust >= 0.50 && buyTrust >= 0.35 && sellNear >= 3 && buyNear >= 2 && dailyVol >= 5 {
		return ConfidenceHigh
	}
	if (sellTrust >= 0.25 || buyTrust >= 0.25) && (sellNear >= 2 || buyNear >= 2) && dailyVol >= 1 {
		return ConfidenceMedium
	}
	return ConfidenceLow
}

// IsSellTrap reports whether the live sell book diverges sharply from clamped
// Sell or has dangerously low diversity/trust (for SRP badges, Spread Scanner,
// Trade Finder).
func IsSellTrap(p ItemPrice) bool {
	if p.RawBestSell > 0 && p.SellRef > 0 && math.Abs(p.RawBestSell-p.SellRef)/p.SellRef > trapDivergenceFraction {
		return true
	}
	return p.SellNearOrders < 2 && p.SellTrust < 0.25
}

// IsBuyTrap reports whether the live buy book diverges sharply from clamped
// Buy or has dangerously low diversity/trust.
func IsBuyTrap(p ItemPrice) bool {
	if p.RawBestBuy > 0 && p.BuyRef > 0 && math.Abs(p.RawBestBuy-p.BuyRef)/p.BuyRef > trapDivergenceFraction {
		return true
	}
	return p.BuyNearOrders < 2 && p.BuyTrust < 0.25
}

// IsBuyDumpHeavy reports whether latest flow indicates heavy selling into buy
// orders (FlowAlpha < 0.25).
func IsBuyDumpHeavy(p ItemPrice) bool {
	return p.FlowAlpha < 0.25 && (p.HSell > 0 || p.HBuy > 0)
}
