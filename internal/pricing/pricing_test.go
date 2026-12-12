package pricing

import (
	"math"
	"testing"
	"time"
)

func makeDailyBars(days int, start time.Time, fn func(i int) HistoryBar) []HistoryBar {
	out := make([]HistoryBar, days)
	for i := 0; i < days; i++ {
		b := fn(i)
		b.Date = start.AddDate(0, 0, i)
		out[i] = b
	}
	return out
}

// TestExecutablePricesHoldTheBook pins the money invariants on books from
// the 2026-12-03 Forge sweep: Ask and Bid are real hub orders (Ask >=
// AskBest, Bid <= BidBest), an ask outside Jita and a
// margin-scam bid never set them, and Mark (worth) stays inside the hub
// spread even when history alone would put it outside.
func TestExecutablePricesHoldTheBook(t *testing.T) {
	now := time.Date(2026, 12, 3, 1, 0, 0, 0, time.UTC)
	const jita, perimeter, jita44, remote = 30000142, 30000144, 60003760, 30000999
	hub := BuyTarget{StationID: jita44, SystemID: jita, Systems: HubScope(10000002)}
	anchorFor := func(lo, hi float64, vol int64) *HistoryAnchor {
		bars := makeDailyBars(14, now.AddDate(0, 0, -14), func(int) HistoryBar {
			return HistoryBar{Lowest: lo, Highest: hi, Average: (lo + hi) / 2, Volume: vol, OrderCount: 40}
		})
		a, ok := ComputeHistoryAnchor(10000002, 1, bars, now)
		if !ok {
			t.Fatalf("anchor %v..%v not computed", lo, hi)
		}
		return &a
	}
	at := func(price float64, vol int64, system int64) Order {
		return Order{Price: price, VolumeRemain: vol, MinVolume: 1, SystemID: system, LocationID: jita44, Range: "station"}
	}
	cases := []struct {
		name               string
		sells, buys        []Order
		anchor             *HistoryAnchor
		askBest, ask       float64
		bidBest, mark      float64 // mark 0: only checked to sit in the spread
		wantAskNearAtLeast int64
	}{{
		// Upgraded 'Malkuth' RLML: 7,861 units at 5,685 behind 5 cheaper
		// units; a 1-unit ask at 900 in a remote system is not the hub's.
		name:    "malkuth",
		sells:   []Order{at(900, 1, remote), at(5679, 3, jita), at(5680, 2, jita), at(5685, 7861, jita), at(5880, 12, jita)},
		buys:    []Order{at(2746, 639, jita), at(2745, 9835, perimeter), at(2738, 1000, jita)},
		anchor:  anchorFor(3480, 3600, 1622),
		askBest: 5679, ask: 5685, bidBest: 2746, wantAskNearAtLeast: 7866,
	}, {
		// Large Caldari Navy Synchronizer: history alone puts worth near
		// 1.33B, but one is on sale for 999.9M; a bait bid at 900M wants
		// 50 units at once.
		name:  "synchronizer",
		sells: []Order{at(999_900_000, 1, jita), at(1_049_000_000, 1, jita), at(1_050_000_000, 8, jita)},
		buys: []Order{{Price: 900_000_000, VolumeRemain: 50, MinVolume: 50, SystemID: jita, LocationID: jita44, Range: "station"},
			at(500_200_000, 1, jita), at(500_100_000, 1, jita), at(10_010_000, 1, jita)},
		anchor:  anchorFor(1_260_000_000, 1_400_000_000, 6),
		askBest: 999_900_000, bidBest: 500_200_000, mark: 999_900_000,
	}, {
		// Thermoelectric Catalysts: history alone puts worth near 372k,
		// under the 411.3k bid the item sells into right now.
		name:    "thermoelectric",
		sells:   []Order{at(783_300, 29, jita), at(783_400, 3000, jita), at(784_500, 1701, jita)},
		buys:    []Order{at(411_300, 200, jita), at(411_200, 564, jita), at(411_000, 834, jita)},
		anchor:  anchorFor(300_000, 450_000, 13024),
		askBest: 783_300, bidBest: 411_300, mark: 411_300,
	}}
	for _, c := range cases {
		p, ok := ComputeItemPrice(10000002, 1, c.sells, c.buys, c.anchor, nil, hub, now)
		if !ok {
			t.Fatalf("%s: no price", c.name)
		}
		if p.AskBest != c.askBest || p.BidBest != c.bidBest {
			t.Errorf("%s: AskBest %v BidBest %v, want %v / %v", c.name, p.AskBest, p.BidBest, c.askBest, c.bidBest)
		}
		if p.Ask < p.AskBest || p.Bid > p.BidBest || p.Bid <= 0 {
			t.Errorf("%s: Ask %v Bid %v break Ask >= AskBest %v, 0 < Bid <= BidBest %v", c.name, p.Ask, p.Bid, p.AskBest, p.BidBest)
		}
		if c.ask > 0 && p.Ask != c.ask {
			t.Errorf("%s: Ask %v, want %v", c.name, p.Ask, c.ask)
		}
		if p.Mark < p.BidBest || p.Mark > p.AskBest || (c.mark > 0 && p.Mark != c.mark) {
			t.Errorf("%s: Mark %v, want inside [%v, %v] (exactly %v when set)", c.name, p.Mark, p.BidBest, p.AskBest, c.mark)
		}
		if p.AskNearVol < c.wantAskNearAtLeast || IsAskSpike(p) && c.wantAskNearAtLeast > 0 {
			t.Errorf("%s: AskNearVol %v (spike %v), want a real wall of at least %v", c.name, p.AskNearVol, IsAskSpike(p), c.wantAskNearAtLeast)
		}
	}
	// A contract-history value (Avatar, 146B) inside a junk spread (best
	// bid 1.97B, one ask at 180B) keeps its value; a crossed book or a
	// buy-only book with no value never moves or makes one.
	if got := ClampMarkToBook(146e9, 1.97e9, 180e9); got != 146e9 {
		t.Errorf("Avatar contract value clamped to %v, want 146B", got)
	}
	if got := ClampMarkToBook(100, 120, 110); got != 100 {
		t.Errorf("crossed book moved Mark to %v, want 100", got)
	}
	if got := ClampMarkToBook(0, 15e6, 0); got != 0 {
		t.Errorf("buy-only book made a Mark of %v, want 0", got)
	}
}

// TestBuyDumpResistance verifies the Akoman-style scenario: 85-95% of daily
// volume fills into buy orders, dragging ESI daily average toward the bid.
// Sell and Mark stay anchored to the true ask/midpoint while FlowAlpha drops near 0.
func TestBuyDumpResistance(t *testing.T) {
	now := time.Date(2026, 12, 1, 12, 0, 0, 0, time.UTC)
	start := now.AddDate(0, 0, -14)
	bars := makeDailyBars(14, start, func(i int) HistoryBar {
		// 90% of volume sold into buy orders at 50M, 10% lifted asks at 80M -> avg = 53M.
		return HistoryBar{
			Lowest:     50_000_000,
			Highest:    80_000_000,
			Average:    53_000_000,
			Volume:     200,
			OrderCount: 40,
		}
	})
	anchor, ok := ComputeHistoryAnchor(10000002, 1234, bars, now)
	if !ok {
		t.Fatal("expected valid HistoryAnchor")
	}
	if anchor.FlowAlpha > 0.15 {
		t.Fatalf("FlowAlpha = %.4f, want <= 0.15 under heavy buy-dump", anchor.FlowAlpha)
	}
	if math.Abs(anchor.HSell-80_000_000) > 1_000 {
		t.Fatalf("HSell = %.0f, want ~80M", anchor.HSell)
	}
	if math.Abs(anchor.HBuy-50_000_000) > 1_000 {
		t.Fatalf("HBuy = %.0f, want ~50M", anchor.HBuy)
	}
	if math.Abs(anchor.HMid-65_000_000) > 1_000 {
		t.Fatalf("HMid = %.0f, want ~65M", anchor.HMid)
	}

	sells := []Order{
		{Price: 79_500_000, VolumeRemain: 30},
		{Price: 80_000_000, VolumeRemain: 40},
		{Price: 80_500_000, VolumeRemain: 50},
		{Price: 81_000_000, VolumeRemain: 50},
	}
	buys := []Order{
		{Price: 50_500_000, VolumeRemain: 40},
		{Price: 50_000_000, VolumeRemain: 60},
		{Price: 49_500_000, VolumeRemain: 60},
	}
	p, ok := ComputeItemPrice(10000002, 1234, sells, buys, &anchor, nil, BuyTarget{}, now)
	if !ok {
		t.Fatal("expected valid ItemPrice")
	}
	if p.SellRef < 78_000_000 || p.SellRef > 82_000_000 {
		t.Fatalf("Sell = %.0f, want anchored near 80M", p.SellRef)
	}
	if p.Mark < 62_000_000 || p.Mark > 68_000_000 {
		t.Fatalf("Mark = %.0f, want anchored near 65M midpoint (not dragged toward 53M avg)", p.Mark)
	}
	if !IsBuyDumpHeavy(p) {
		t.Fatalf("expected IsBuyDumpHeavy=true for FlowAlpha=%.3f", p.FlowAlpha)
	}
}

// TestWideBookMarkLeansTowardAskTrades pins the hull fix: on a wide book
// whose trades clear near the ask, Mark leans to where the item trades
// (95M, not the 90M midpoint), while a tight book keeps the midpoint
// blend held inside its live spread (the blend reads 91M, under the 99M
// best bid, so Mark is the bid).
func TestWideBookMarkLeansTowardAskTrades(t *testing.T) {
	now := time.Date(2026, 12, 1, 12, 0, 0, 0, time.UTC)
	bars := makeDailyBars(14, now.AddDate(0, 0, -14), func(int) HistoryBar {
		return HistoryBar{Lowest: 80_000_000, Highest: 100_000_000, Average: 95_000_000, Volume: 20, OrderCount: 10}
	})
	anchor, ok := ComputeHistoryAnchor(10000002, 638, bars, now)
	if !ok || math.Abs(anchor.TradePos-0.75) > 1e-9 {
		t.Fatalf("anchor = %+v (ok %v), want TradePos 0.75", anchor, ok)
	}
	sells := []Order{{Price: 100_000_000, VolumeRemain: 4}, {Price: 100_000_000, VolumeRemain: 4}, {Price: 100_100_000, VolumeRemain: 4}}
	wide, ok := ComputeItemPrice(10000002, 638, sells, []Order{{Price: 80_000_000, VolumeRemain: 4}, {Price: 80_000_000, VolumeRemain: 4}, {Price: 79_900_000, VolumeRemain: 4}}, &anchor, nil, BuyTarget{}, now)
	if !ok || math.Abs(wide.Mark/95_000_000-1) > 0.01 {
		t.Errorf("wide book Mark = %.0f (Buy %.0f, Sell %.0f), want about 95M", wide.Mark, wide.BuyRef, wide.SellRef)
	}
	tight, ok := ComputeItemPrice(10000002, 638, sells, []Order{{Price: 99_000_000, VolumeRemain: 4}, {Price: 99_000_000, VolumeRemain: 4}, {Price: 98_900_000, VolumeRemain: 4}}, &anchor, nil, BuyTarget{}, now)
	if mid := ClampMarkToBook(clamp(0.25*(tight.BuyRef+tight.SellRef)+0.5*tight.HMid, tight.BuyRef, tight.SellRef), tight.BidBest, tight.AskBest); !ok || math.Abs(tight.Mark-mid) > 1 || tight.Mark != 99_000_000 {
		t.Errorf("tight book Mark = %.0f, want the midpoint blend %.0f", tight.Mark, mid)
	}
}

// TestSingleSellerJokeOrderResistance verifies that a single sell order at
// 3x-10x normal price collapses SellTrust and keeps Sell tightly clamped near HSell.
func TestSingleSellerJokeOrderResistance(t *testing.T) {
	now := time.Date(2026, 12, 1, 12, 0, 0, 0, time.UTC)
	bars := makeDailyBars(14, now.AddDate(0, 0, -14), func(i int) HistoryBar {
		return HistoryBar{Lowest: 90, Highest: 100, Average: 96, Volume: 100, OrderCount: 25}
	})
	anchor, ok := ComputeHistoryAnchor(10000002, 42, bars, now)
	if !ok {
		t.Fatal("expected valid anchor")
	}

	for _, mult := range []float64{3.0, 10.0} {
		sells := []Order{{Price: 100 * mult, VolumeRemain: 50}}
		buys := []Order{
			{Price: 90, VolumeRemain: 50},
			{Price: 89, VolumeRemain: 50},
			{Price: 88, VolumeRemain: 50},
		}
		p, ok := ComputeItemPrice(10000002, 42, sells, buys, &anchor, nil, BuyTarget{}, now)
		if !ok {
			t.Fatalf("mult %.0fx: expected valid ItemPrice", mult)
		}
		if p.SellTrust > 0.05 {
			t.Fatalf("mult %.0fx: SellTrust = %.4f, want <= 0.05", mult, p.SellTrust)
		}
		if p.SellRef > 103 {
			t.Fatalf("mult %.0fx: Sell = %.2f, want tightly clamped near 100", mult, p.SellRef)
		}
		if p.RawBestSell != 100*mult {
			t.Fatalf("mult %.0fx: RawBestSell = %.2f, want %.2f", mult, p.RawBestSell, 100*mult)
		}
		if !IsSellTrap(p) {
			t.Fatalf("mult %.0fx: expected IsSellTrap=true", mult)
		}
	}
}

// TestBookStuffingResistance verifies that adding 50,000 fake units at 10x
// price does not move P_sell* because fill depth Q is anchored to realized
// daily volume rather than listed book volume.
func TestBookStuffingResistance(t *testing.T) {
	normalSells := []Order{
		{Price: 100, VolumeRemain: 20},
		{Price: 101, VolumeRemain: 20},
		{Price: 102, VolumeRemain: 20},
	}
	stuffedSells := append(append([]Order(nil), normalSells...), Order{Price: 1000, VolumeRemain: 50_000})

	q := TargetFillDepth(100) // ceil(25) = 25
	pNormal, _, _ := DepthMedian(normalSells, q, false)
	pStuffed, _, _ := DepthMedian(stuffedSells, q, false)
	if pNormal != pStuffed {
		t.Fatalf("book stuffing shifted P_sell*: normal=%.2f stuffed=%.2f", pNormal, pStuffed)
	}
	if pStuffed != 100 {
		t.Fatalf("P_sell* = %.2f, want 100 (median unit 13 of 25)", pStuffed)
	}
}

// TestMarginScamBuyFilter verifies that buy orders with min_volume > Q_buy are
// excluded from Buy, RawBestBuy, and WalkBook.
func TestMarginScamBuyFilter(t *testing.T) {
	now := time.Date(2026, 12, 1, 12, 0, 0, 0, time.UTC)
	bars := makeDailyBars(14, now.AddDate(0, 0, -14), func(i int) HistoryBar {
		return HistoryBar{Lowest: 100, Highest: 120, Average: 110, Volume: 20, OrderCount: 10}
	})
	anchor, ok := ComputeHistoryAnchor(10000002, 99, bars, now)
	if !ok {
		t.Fatal("expected anchor")
	}
	// DailyVolume14d = 20 -> Q_buy = ceil(0.25 * 20) = 5.
	// Scam order requires min_volume = 100 (> 5) at 500 ISK.
	buys := []Order{
		{Price: 500, VolumeRemain: 100, MinVolume: 100, IsBuy: true},
		{Price: 101, VolumeRemain: 10, MinVolume: 1, IsBuy: true},
		{Price: 100, VolumeRemain: 10, MinVolume: 1, IsBuy: true},
		{Price: 99, VolumeRemain: 10, MinVolume: 1, IsBuy: true},
	}
	sells := []Order{
		{Price: 120, VolumeRemain: 10},
		{Price: 121, VolumeRemain: 10},
		{Price: 122, VolumeRemain: 10},
	}
	p, ok := ComputeItemPrice(10000002, 99, sells, buys, &anchor, nil, BuyTarget{}, now)
	if !ok {
		t.Fatal("expected ItemPrice")
	}
	if p.RawBestBuy != 101 {
		t.Fatalf("RawBestBuy = %.2f, want 101 (scam bid at 500 must be excluded)", p.RawBestBuy)
	}
	if p.BuyRef > 105 {
		t.Fatalf("Buy = %.2f, want near 100 (scam bid must not inflate Buy)", p.BuyRef)
	}

	// WalkBook for 5 units must skip the scam bid (min_volume=100) and fill at 101.
	w := WalkBook(buys, "buy", 5)
	if w.FilledQty != 5 || w.BestUnitPrice != 101 || w.AvgUnitPrice != 101 {
		t.Fatalf("WalkBook(buy, 5) = %+v, want filled=5 at 101", w)
	}
}

// TestLegitimateRepricing verifies that 8+ competing sellers at a +25% new
// price with 2 days of higher highest prints causes Sell to converge smoothly.
func TestLegitimateRepricing(t *testing.T) {
	now := time.Date(2026, 12, 1, 12, 0, 0, 0, time.UTC)
	bars := makeDailyBars(14, now.AddDate(0, 0, -14), func(i int) HistoryBar {
		if i >= 12 {
			return HistoryBar{Lowest: 112, Highest: 125, Average: 121, Volume: 100, OrderCount: 30}
		}
		return HistoryBar{Lowest: 90, Highest: 100, Average: 95, Volume: 100, OrderCount: 30}
	})
	anchor, ok := ComputeHistoryAnchor(10000002, 77, bars, now)
	if !ok {
		t.Fatal("expected anchor")
	}
	if anchor.RecentHigh2d < 124 || anchor.RecentHigh2d > 126 {
		t.Fatalf("RecentHigh2d = %.2f, want ~125", anchor.RecentHigh2d)
	}

	sells := make([]Order, 8)
	for i := range sells {
		sells[i] = Order{Price: 125 + float64(i)*0.2, VolumeRemain: 20}
	}
	buys := []Order{
		{Price: 112, VolumeRemain: 30},
		{Price: 111, VolumeRemain: 30},
		{Price: 110, VolumeRemain: 30},
	}
	p, ok := ComputeItemPrice(10000002, 77, sells, buys, &anchor, nil, BuyTarget{}, now)
	if !ok {
		t.Fatal("expected ItemPrice")
	}
	if p.SellRef < 115 || p.SellRef > 126 {
		t.Fatalf("Sell = %.2f, want smooth convergence into [115, 126]", p.SellRef)
	}
	if p.SellTrust < 0.55 {
		t.Fatalf("SellTrust = %.3f, want >= 0.55 with 8 sellers and 2-day corroboration", p.SellTrust)
	}
}

// TestSingleTradeAndMultiOrderOneSidedClassification verifies that single-trade
// buy-side days and narrow multi-order buy-dump days do not corrupt HSell,
// while a persistent crash with competing sellers still lets HSell/Sell step down.
func TestSingleTradeAndMultiOrderOneSidedClassification(t *testing.T) {
	now := time.Date(2026, 12, 1, 12, 0, 0, 0, time.UTC)

	// Scenario A: single-trade buy-side days and a 1-day narrow buy dump.
	bars := makeDailyBars(14, now.AddDate(0, 0, -14), func(i int) HistoryBar {
		switch i {
		case 0, 5, 10:
			// Single-trade buy dump at 50M.
			return HistoryBar{Lowest: 50_000_000, Highest: 50_000_000, Average: 50_000_000, Volume: 1, OrderCount: 1}
		case 13:
			// Multi-order buy-only dump across 3 buy ticks (49M..50M) with zero ask lifts.
			return HistoryBar{Lowest: 49_000_000, Highest: 50_000_000, Average: 49_500_000, Volume: 100, OrderCount: 25}
		default:
			return HistoryBar{Lowest: 50_000_000, Highest: 80_000_000, Average: 72_000_000, Volume: 50, OrderCount: 20}
		}
	})
	anchor, ok := ComputeHistoryAnchor(10000002, 55, bars, now)
	if !ok {
		t.Fatal("expected anchor")
	}
	if math.Abs(anchor.HSell-80_000_000) > 100_000 {
		t.Fatalf("HSell = %.0f, corrupted by buy-side single/multi-order dumps (want ~80M)", anchor.HSell)
	}

	// Scenario B (Guardrail 1 crash escape hatch): 4 consecutive low days AND
	// 5 competing live sellers moved down to 50M -> Sell must step down cleanly.
	crashBars := makeDailyBars(14, now.AddDate(0, 0, -14), func(i int) HistoryBar {
		if i >= 10 {
			return HistoryBar{Lowest: 49_000_000, Highest: 50_000_000, Average: 49_500_000, Volume: 80, OrderCount: 25}
		}
		return HistoryBar{Lowest: 50_000_000, Highest: 80_000_000, Average: 72_000_000, Volume: 50, OrderCount: 20}
	})
	crashAnchor, ok := ComputeHistoryAnchor(10000002, 55, crashBars, now)
	if !ok {
		t.Fatal("expected crash anchor")
	}
	crashSells := []Order{
		{Price: 50_000_000, VolumeRemain: 20},
		{Price: 50_200_000, VolumeRemain: 20},
		{Price: 50_400_000, VolumeRemain: 20},
		{Price: 50_600_000, VolumeRemain: 20},
		{Price: 50_800_000, VolumeRemain: 20},
	}
	crashBuys := []Order{
		{Price: 48_500_000, VolumeRemain: 30},
		{Price: 48_000_000, VolumeRemain: 30},
		{Price: 47_500_000, VolumeRemain: 30},
	}
	cp, ok := ComputeItemPrice(10000002, 55, crashSells, crashBuys, &crashAnchor, nil, BuyTarget{}, now)
	if !ok {
		t.Fatal("expected crash ItemPrice")
	}
	if cp.SellRef > 58_000_000 {
		t.Fatalf("crash escape hatch failed: Sell = %.0f froze high near 80M (want <= 58M)", cp.SellRef)
	}
}

// TestFallbackContractParity verifies that thin/contract-only items emit valid
// ItemPrice structs with accurate Source and Confidence, and outside fallbacks
// expire cleanly after 48h while stale own rows honor the floor rule.
func TestFallbackContractParity(t *testing.T) {
	now := time.Date(2026, 12, 1, 12, 0, 0, 0, time.UTC)

	// Contract-only supercapital (no market orders).
	contractEst := FromContractHistory(10000002, 11567, 180_000_000_000, now.Add(-time.Hour))
	p, ok := ResolveFallback(FallbackInputs{
		RegionID:    10000002,
		TypeID:      11567,
		ContractEst: &contractEst,
	}, now)
	if !ok {
		t.Fatal("expected contract_history fallback to resolve")
	}
	if p.Source != SourceContractHistory || p.Confidence != ConfidenceFallback || p.Mark != 180_000_000_000 {
		t.Fatalf("unexpected contract fallback: %+v", p)
	}

	// Expired outside fallback (>48h) yields to stale own row (floor rule).
	staleOwn := ItemPrice{
		RegionID: 10000002, TypeID: 34, BuyRef: 4.0, SellRef: 5.0, Mark: 4.5,
		Confidence: ConfidenceHigh, Source: SourceRegionMicrostructure,
		UpdatedAt: now.Add(-10 * time.Hour),
	}
	expiredFB := FromOutsideFallback(10000002, 34, 6.0, 5.5, now.Add(-49*time.Hour))
	p2, ok := ResolveFallback(FallbackInputs{
		RegionID:    10000002,
		TypeID:      34,
		RegionMicro: &staleOwn,
		OutsideFB:   &expiredFB,
	}, now)
	if !ok {
		t.Fatal("expected stale own row floor rule")
	}
	if p2.Source != SourceRegionMicrostructure || p2.Confidence != ConfidenceLow || p2.SellRef != 5.0 {
		t.Fatalf("unexpected floor rule result: %+v", p2)
	}

	// Fresh outside fallback (<48h) beats stale own row (>3h).
	freshFB := FromOutsideFallback(10000002, 34, 6.0, 5.0, now.Add(-2*time.Hour))
	p3, ok := ResolveFallback(FallbackInputs{
		RegionID:    10000002,
		TypeID:      34,
		RegionMicro: &staleOwn,
		OutsideFB:   &freshFB,
	}, now)
	if !ok || p3.Source != SourceOutsideFallback || p3.Confidence != ConfidenceFallback || p3.Mark != 5.5 {
		t.Fatalf("unexpected fresh outside fallback result: %+v", p3)
	}
}

// TestWalkBookSlippageAndFinalPartial verifies non-negative SlippagePct on
// both sell and buy walks, final-transaction partial order handling (where
// volume_remain < min_volume), and WalkBookWithFallback unfilled valuation.
func TestWalkBookSlippageAndFinalPartial(t *testing.T) {
	sells := []Order{
		{Price: 100, VolumeRemain: 10},
		{Price: 120, VolumeRemain: 10},
	}
	wSell, totalSell := WalkBookWithFallback(sells, "sell", 25, 110)
	if wSell.FilledQty != 20 || wSell.UnfilledQty != 5 {
		t.Fatalf("sell walk fill = %+v", wSell)
	}
	if math.Abs(wSell.AvgUnitPrice-110) > 1e-9 || math.Abs(wSell.SlippagePct-0.10) > 1e-9 {
		t.Fatalf("sell walk avg/slippage = %+v, want 110 / 0.10", wSell)
	}
	// 5 unfilled units price at max(WorstUnitPrice=120, fallback=110) = 120.
	wantTotal := 10*100.0 + 10*120.0 + 5*120.0
	if math.Abs(totalSell-wantTotal) > 1e-9 {
		t.Fatalf("totalSell = %.2f, want %.2f", totalSell, wantTotal)
	}

	// Buy side: includes a legitimate partially-filled final order (min_volume=10, volume_remain=4)
	// and a margin-scam order (min_volume=100, volume_remain=100).
	buys := []Order{
		{Price: 500, VolumeRemain: 100, MinVolume: 100, IsBuy: true},
		{Price: 100, VolumeRemain: 4, MinVolume: 10, IsBuy: true},
		{Price: 80, VolumeRemain: 10, MinVolume: 1, IsBuy: true},
	}
	wBuy := WalkBook(buys, "buy", 8)
	if wBuy.FilledQty != 8 || wBuy.BestUnitPrice != 100 || wBuy.WorstUnitPrice != 80 {
		t.Fatalf("buy walk = %+v", wBuy)
	}
	// Avg = (4*100 + 4*80)/8 = 90 -> slippage = (100 - 90)/100 = 0.10 (positive).
	if math.Abs(wBuy.AvgUnitPrice-90) > 1e-9 || math.Abs(wBuy.SlippagePct-0.10) > 1e-9 {
		t.Fatalf("buy walk avg/slippage = %+v, want 90 / 0.10", wBuy)
	}
}

// TestDormantDailyVolumeAndRollingBackfill verifies dormant items report zero
// trailing 14-day calendar volume and rolling backfill emits consistent dates.
func TestDormantDailyVolumeAndRollingBackfill(t *testing.T) {
	now := time.Date(2026, 12, 1, 12, 0, 0, 0, time.UTC)
	oldStart := now.AddDate(0, 0, -60)
	bars := makeDailyBars(10, oldStart, func(i int) HistoryBar {
		return HistoryBar{Lowest: 100, Highest: 120, Average: 110, Volume: 50, OrderCount: 10}
	})
	anchor, ok := ComputeHistoryAnchor(10000002, 777, bars, now)
	if !ok {
		t.Fatal("expected anchor")
	}
	if anchor.DailyVolume14d != 0 {
		t.Fatalf("dormant item DailyVolume14d = %.2f, want 0", anchor.DailyVolume14d)
	}
	series := ComputeRollingDailySeries(10000002, 777, bars)
	if len(series) != 10 {
		t.Fatalf("rolling series len = %d, want 10", len(series))
	}
	for _, pt := range series {
		if pt.Source != SourceHistoryBackfill || pt.Buy > pt.Mark || pt.Mark > pt.Sell {
			t.Fatalf("invalid rolling backfill point: %+v", pt)
		}
	}
}

// TestSupercapAndATShipThinBookContractHandoff verifies that buy-only troll
// bids and untraded single-ask books (Titans, Supercarriers, AT ships) never
// manufacture a fake Fair Mark and hand off Sell/Mark cleanly to contract_history.
func TestSupercapAndATShipThinBookContractHandoff(t *testing.T) {
	now := time.Date(2026, 12, 1, 12, 0, 0, 0, time.UTC)

	// 1. Nyx: buy-only troll bid in The Forge (1.7B), zero sells, zero history.
	nyxBuys := []Order{{Price: 1.707e9, VolumeRemain: 1, MinVolume: 1, Duration: 90}}
	nyxBook, ok := ComputeItemPrice(10000002, 23913, nil, nyxBuys, nil, nil, BuyTarget{}, now)
	if !ok {
		t.Fatal("expected buy-only row for Nyx")
	}
	if nyxBook.SellRef != 0 || nyxBook.Mark != 0 {
		t.Fatalf("buy-only troll bid must not set Sell or Mark: got sell=%.0f mark=%.0f", nyxBook.SellRef, nyxBook.Mark)
	}
	if !nyxBook.NoMarket {
		t.Fatal("buy-only Nyx book must trigger thin-book contract handoff")
	}
	nyxTV := FromContractHistory(10000002, 23913, 40.27e9, now.Add(-time.Hour))
	nyxResolved, ok := ResolveFallback(FallbackInputs{
		RegionID: 10000002, TypeID: 23913, RegionMicro: &nyxBook, ContractEst: &nyxTV,
	}, now)
	if !ok || nyxResolved.Source != SourceContractHistory || nyxResolved.Mark != 40.27e9 || nyxResolved.SellRef != 40.27e9 {
		t.Fatalf("Nyx resolved = %+v, want contract_history 40.27B", nyxResolved)
	}
	if nyxResolved.BuyRef != 1.707e9 {
		t.Errorf("Nyx live Buy telemetry lost: got %.0f, want 1.707B", nyxResolved.BuyRef)
	}

	// 2. Avatar: 1 lone sell at 180B + troll buy at 1.97B, zero history -> hands off to 142.7B contract estimate.
	avatarSells := []Order{{Price: 180e9, VolumeRemain: 1, MinVolume: 1, Duration: 90}}
	avatarBuys := []Order{{Price: 1.969e9, VolumeRemain: 1, MinVolume: 1, Duration: 90}}
	avatarBook, ok := ComputeItemPrice(10000002, 11567, avatarSells, avatarBuys, nil, nil, BuyTarget{}, now)
	if !ok || !avatarBook.NoMarket {
		t.Fatalf("Avatar 1-ask untraded book must trigger contract handoff: %+v", avatarBook)
	}
	// Even without contract history, Mark must not be dragged down to 91B by the 1.97B troll bid.
	if avatarBook.Mark != 180e9 {
		t.Errorf("Avatar untraded wide-spread Mark = %.0f, want 180B (not dragged to 91B by troll bid)", avatarBook.Mark)
	}
	avatarTV := FromContractHistory(10000002, 11567, 142.7e9, now.Add(-time.Hour))
	avatarResolved, ok := ResolveFallback(FallbackInputs{
		RegionID: 10000002, TypeID: 11567, RegionMicro: &avatarBook, ContractEst: &avatarTV,
	}, now)
	if !ok || avatarResolved.Source != SourceContractHistory || avatarResolved.Mark != 142.7e9 {
		t.Fatalf("Avatar resolved = %+v, want contract_history 142.7B", avatarResolved)
	}

	// 3. Chameleon (AT ship): buy-only 250M troll bid, NO contract estimate yet -> Mark=0 (honest gap).
	chamBuys := []Order{{Price: 250.3e6, VolumeRemain: 1, MinVolume: 1, Duration: 90}}
	chamBook, ok := ComputeItemPrice(10000002, 33675, nil, chamBuys, nil, nil, BuyTarget{}, now)
	if !ok || chamBook.Mark != 0 || chamBook.SellRef != 0 || chamBook.BuyRef != 250.3e6 {
		t.Fatalf("Chameleon buy-only AT ship = %+v, want Buy=250.3M Sell=0 Mark=0", chamBook)
	}

	// 4. Lone 1-order history bar (AT ship fat-finger dump) produces no anchor.
	loneBar := []HistoryBar{{
		Date: now.AddDate(0, 0, -5), Lowest: 281e6, Highest: 281e6, Average: 281e6, Volume: 1, OrderCount: 1,
	}}
	if _, ok := ComputeHistoryAnchor(10000002, 77726, loneBar, now); ok {
		t.Fatal("single 1-order history bar must not create an authoritative HistoryAnchor")
	}

	// 5. Expired (>90d) history anchor must neither carry forward Sell/Mark nor crush live Buy.
	expiredAnchor := &HistoryAnchor{
		RegionID: 10000002, TypeID: 77726,
		HSell: 281e6, HBuy: 281e6, HMid: 281e6,
		MadLogSell: MinLogSigma, MadLogBuy: MinLogSigma,
		LastHistoryDate: now.AddDate(0, 0, -234),
	}
	cybeleBuys := []Order{{Price: 90.4e9, VolumeRemain: 1, MinVolume: 1, Duration: 90}}
	cybeleBook, ok := ComputeItemPrice(10000002, 77726, nil, cybeleBuys, expiredAnchor, nil, BuyTarget{}, now)
	if !ok || cybeleBook.SellRef != 0 || cybeleBook.Mark != 0 || cybeleBook.BuyRef != 90.4e9 {
		t.Fatalf("Cybele with 234d expired anchor = %+v, want Sell=0 Mark=0 Buy=90.4B", cybeleBook)
	}

	// 6. Erebus: stale history-inflated Buy (179B) above contract Sell (142.5B)
	// must cap Buy back to live RawBestBuy (1.36B) on contract_history handoff.
	erebusBook := ItemPrice{
		RegionID: 10000002, TypeID: 671,
		BuyRef: 179.15e9, SellRef: 180e9, Mark: 180e9,
		RawBestBuy: 1.36e9, RawBestSell: 0,
		DailyVolume14d: 0, SellNearOrders: 0, NoMarket: true,
		Source: SourceRegionMicrostructure, UpdatedAt: now,
	}
	erebusTV := FromContractHistory(10000002, 671, 142.58e9, now.Add(-time.Hour))
	erebusResolved, ok := ResolveFallback(FallbackInputs{
		RegionID: 10000002, TypeID: 671, RegionMicro: &erebusBook, ContractEst: &erebusTV,
	}, now)
	if !ok || erebusResolved.Source != SourceContractHistory || erebusResolved.SellRef != 142.58e9 || erebusResolved.BuyRef != 1.36e9 {
		t.Fatalf("Erebus resolved = %+v, want contract_history Sell=142.58B Buy=1.36B", erebusResolved)
	}
}

func TestMarkUnconstrainedBeforeBookClamp(t *testing.T) {
	now := time.Date(2026, 12, 12, 12, 0, 0, 0, time.UTC)
	anchor := &HistoryAnchor{
		RegionID:        10000002,
		TypeID:          34,
		HSell:           120,
		HBuy:            110,
		HMid:            115,
		MadLogSell:      0.03,
		MadLogBuy:       0.03,
		DailyVolume14d:  500,
		FlowAlpha:       0.5,
		LastHistoryDate: now.AddDate(0, 0, -1),
	}
	// A single thin live ask at 100 sits below the 115 history midpoint:
	// Mark clamps to AskBest (100), while MarkUnconstrained preserves the
	// pre-clamp value above 100 for Trends.
	hub := BuyTarget{StationID: HubStations[10000002], SystemID: 30000142, Systems: HubScope(10000002)}
	sells := []Order{{Price: 100, VolumeRemain: 5, LocationID: HubStations[10000002], SystemID: 30000142, Duration: 90}}
	buys := []Order{{Price: 95, VolumeRemain: 500, LocationID: HubStations[10000002], SystemID: 30000142, Duration: 90, IsBuy: true, Range: "station"}}

	got, ok := ComputeItemPrice(10000002, 34, sells, buys, anchor, nil, hub, now)
	if !ok {
		t.Fatal("ComputeItemPrice returned !ok")
	}
	if got.Mark != 100 {
		t.Fatalf("Mark = %.4f, want 100 (clamped to AskBest)", got.Mark)
	}
	if got.MarkUnconstrained <= got.Mark {
		t.Fatalf("MarkUnconstrained = %.4f, want > Mark (%.4f)", got.MarkUnconstrained, got.Mark)
	}
	if got.UnconstrainedMark() != got.MarkUnconstrained {
		t.Fatalf("UnconstrainedMark() = %.4f, want %.4f", got.UnconstrainedMark(), got.MarkUnconstrained)
	}
	if fallback := (ItemPrice{Mark: 42}).UnconstrainedMark(); fallback != 42 {
		t.Fatalf("zero MarkUnconstrained fallback = %.4f, want 42", fallback)
	}
}
