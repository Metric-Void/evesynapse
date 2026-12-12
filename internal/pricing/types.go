// Package pricing implements EveSynapse's unified 3-layer microstructure
// pricing engine. It is pure and standalone: no database, HTTP, or
// truevalue imports.
//
// Layer 2 (HistoryAnchor): side-separated 14-day exponentially weighted
// history medians (HSell, HBuy, HMid) with log-space MAD scaling and
// single-trade/one-sided day classification.
//
// Layer 1 (DepthMedian / WalkBook): volume-anchored live order book depth
// medians and deterministic order-book walks with buy-side margin-scam
// filtering.
//
// Layer 3 (ComputeItemPrice): credibility-weighted log-space clamping of
// live depth medians against historical anchors to produce canonical
// Buy, Sell, and Mark prices.
package pricing

import "time"

const (
	ConfidenceHigh     = "high"
	ConfidenceMedium   = "medium"
	ConfidenceLow      = "low"
	ConfidenceFallback = "fallback"

	SourceRegionMicrostructure  = "region_microstructure"
	SourceHubMicrostructure     = "hub_microstructure"
	SourceContractHistory       = "contract_history"
	SourceOutsideFallback       = "outside_fallback"
	SourceBuildCost             = "build_cost"
	SourceHistoryBackfill       = "esi_history_backfill"
	SourceBlueprintMedian       = "blueprint_median"
	SourceBlueprintRunsEstimate = "blueprint_runs_estimate"
	SourceBlueprintFormula      = "blueprint_formula"

	// Evidence levels rank the strength of the data behind an ItemPrice,
	// ordered strongest to weakest.
	EvidenceOrderBook     = "order_book"
	EvidenceConfirmedSale = "confirmed_sale"
	EvidenceLikelySale    = "likely_sale"
	EvidenceAskOnly       = "ask_only"
	EvidenceEstimate      = "estimate"

	// DealEvidenceAbyssal is a contract's deal evidence when its only
	// priced lines are abyssal: abyssal values come from the abyssal
	// model, which carries its own weight, so they never weaken a deal
	// (Nate, 2026-12-02: abyssal deals stay deals).
	DealEvidenceAbyssal = "abyssal"

	// Blueprint formula classes stored in blueprint_formula_inputs.
	BPClassT1BPO      = "t1_bpo"
	BPClassT2Invented = "t2_invented"
	BPClassDropMargin = "drop_margin"
	BPClassNone       = "none"
)

// HistoryBar is one daily ESI market history bar (GET /markets/{region}/history/).
type HistoryBar struct {
	Date       time.Time
	Average    float64
	Highest    float64
	Lowest     float64
	Volume     int64
	OrderCount int64
}

// Order is one live market order from GET /markets/{region}/orders/.
type Order struct {
	Price        float64
	VolumeRemain int64
	MinVolume    int64
	Duration     int32
	LocationID   int64
	SystemID     int64
	Range        string
	IsBuy        bool
}

// BuyTarget is the hub a book walk trades at. Buy orders count when
// they sit in one of Systems or their range reaches StationID; sell
// orders count when they sit in one of Systems. A zero StationID and
// SystemID with no Systems disables both filters (the whole region).
type BuyTarget struct {
	StationID int64
	SystemID  int64
	// Systems is the hub scope (HubSystems): the solar systems whose
	// orders a trader at the hub can use. Empty means the whole region.
	Systems map[int64]bool
	// JumpsFrom returns the stargate jump distance from systemID to
	// SystemID (false when unknown or unreachable). Nil skips jump-count
	// checks for numeric ranges across different systems.
	JumpsFrom func(systemID int64) (int, bool)
}

// HubStations is each hub region's main trade station: the market an
// appraisal in that region is centered on, and the book Mark reads its
// spread from when the region-wide book is crossed.
var HubStations = map[int64]int64{
	10000002: 60003760, // The Forge: Jita IV - Moon 4 - Caldari Navy Assembly Plant
	10000043: 60008494, // Domain: Amarr VIII (Oris) - Emperor Family Academy
	10000032: 60011866, // Sinq Laison: Dodixie IX - Moon 20 - Federation Navy Assembly Plant
	10000030: 60004588, // Heimatar: Rens VI - Moon 8 - Brutor Tribe Treasury
	10000042: 60005686, // Metropolis: Hek VIII - Moon 12 - Boundless Creation Factory
}

// HubSystems is each hub region's trading scope: the solar systems whose
// orders count toward the executable prices (Ask, Bid, AskBest, BidBest)
// and the book walks: each hub's own system, so a station trader at the
// hub never pairs orders from another system (Nate, 2026-12-02: The
// Forge is Jita only). A buy order elsewhere still counts when its range
// reaches the hub station, since a seller at the hub fills it there. A
// region with no entry uses its whole book.
var HubSystems = map[int64][]int64{
	10000002: {30000142}, // The Forge: Jita
	10000043: {30002187}, // Domain: Amarr
	10000032: {30002659}, // Sinq Laison: Dodixie
	10000030: {30002510}, // Heimatar: Rens
	10000042: {30002053}, // Metropolis: Hek
}

// HubScope returns regionID's HubSystems as a set, nil for a region
// without a hub (the whole book counts).
func HubScope(regionID int64) map[int64]bool {
	systems := HubSystems[regionID]
	if len(systems) == 0 {
		return nil
	}
	out := make(map[int64]bool, len(systems))
	for _, id := range systems {
		out[id] = true
	}
	return out
}

// HistoryAnchor is the Layer 2 side-separated historical anchor for one
// (region, type) pair.
type HistoryAnchor struct {
	RegionID        int32
	TypeID          int32
	HSell           float64   // 14d exponentially weighted median of trimmed daily highest
	HBuy            float64   // 14d exponentially weighted median of trimmed daily lowest
	HMid            float64   // 14d exponentially weighted median of daily midpoint
	MadLogSell      float64   // Consistent rolling MAD of log(highest) for Layer 3 z-score scaling
	MadLogBuy       float64   // Consistent rolling MAD of log(lowest) for Layer 3 z-score scaling
	DailyVolume14d  float64   // 14d calendar-aware median daily traded volume
	FlowAlpha       float64   // 0..1 latest daily flow ratio (0 = buy-dump heavy, 1 = ask-lift heavy)
	TradePos        float64   // 0..1 14d weighted median of the daily flow ratio (where trades sit in the day's range); 0 = unknown
	RecentHigh2d    float64   // Corroborated 2-day recent highest print (0 if not agreeing)
	RecentLow2d     float64   // Corroborated 2-day recent lowest print (0 if not agreeing)
	LastHistoryDate time.Time // Most recent ESI history bar date used
	UpdatedAt       time.Time
}

// ItemPrice is the Layer 3 canonical live-clamped (or fallback-resolved)
// price snapshot for one (region, type) pair.
type ItemPrice struct {
	RegionID int32
	TypeID   int32
	// BuyRef and SellRef are the history-blended references: each side's depth
	// median pulled toward its history anchor by how far the book can be
	// trusted. They resist joke orders and carry a price through an empty
	// side, so they serve spike and trap checks, guards and carry-forward.
	// They are not prices anyone can trade at (they can sit inside the
	// spread): never show them as a buy or sell price. Ask and Bid are.
	BuyRef  float64
	SellRef float64
	// Mark is the value (worth): the book and history midpoint, leaning
	// toward trades on wide books, then held inside the live hub spread
	// [BidBest, AskBest] (ClampMarkToBook).
	Mark float64
	// MarkUnconstrained is Mark before ClampMarkToBook holds it inside
	// the live hub spread [BidBest, AskBest]. Trends and value-move
	// tracking read this so thin live orders on the hub book do not
	// distort daily closes or trend calculations. Zero on legacy or
	// fallback rows means equal to Mark (see UnconstrainedMark).
	MarkUnconstrained float64
	RawBestBuy        float64 // Filtered live highest buy, whole region (trap checks)
	RawBestSell       float64 // Filtered live lowest sell, whole region (trap checks)
	// The executable prices, from the hub scope (HubSystems) with bait
	// buy orders removed (min_volume above the fill target, or a range
	// that does not reach the hub). AskBest and BidBest are the best
	// orders; Ask and Bid the depth median over the fill target
	// (TargetFillDepth), so Ask >= AskBest and Bid <= BidBest always.
	AskBest float64
	BidBest float64
	Ask     float64
	Bid     float64
	// Units and orders within 5% of the best order on each hub side: the
	// depth that backs it. A one-seller wall of 7,000 units is real
	// depth; one unit from one seller is not.
	AskNearVol     int64
	BidNearVol     int64
	AskNearOrders  int
	BidNearOrders  int
	HSell          float64 // From HistoryAnchor
	HBuy           float64 // From HistoryAnchor
	HMid           float64 // From HistoryAnchor
	FlowAlpha      float64 // 0..1 daily buy-vs-sell flow ratio
	SellTrust      float64 // Layer 3 weight w_sell in [0, 1]
	BuyTrust       float64 // Layer 3 weight w_buy in [0, 1]
	SellNearOrders int     // Distinct sell orders within 5% of P_sell*
	BuyNearOrders  int     // Distinct buy orders within 5% of P_buy*
	DailyVolume14d float64 // Median daily volume over 14d
	Confidence     string  // "high" | "medium" | "low" | "fallback"
	Source         string  // "region_microstructure" | "hub_microstructure" | "contract_history" | "outside_fallback" | "build_cost" | "blueprint_*"
	Evidence       string  // "order_book" | "confirmed_sale" | "likely_sale" | "ask_only" | "estimate"
	Samples        int     // sample count behind contract evidence (0 for order book / formula)
	// NoMarket: the item has no real market here (NoRealMarket): its
	// value comes from contract evidence or trades, never the book, and
	// every tool prices it at Mark. Set at ingest, stored, read by all.
	NoMarket bool
	// Seeded: the best sell order is an NPC seed (a fixed CCP price,
	// e.g. structure blueprints): a real market however rarely it trades.
	Seeded    bool
	Note      string // plain-English basis (e.g. "from 14 likely sales", "estimated from BPO + research time")
	UpdatedAt time.Time
}

// UnconstrainedMark returns MarkUnconstrained when set, else Mark.
func (p ItemPrice) UnconstrainedMark() float64 {
	if p.MarkUnconstrained > 0 {
		return p.MarkUnconstrained
	}
	return p.Mark
}

// BlueprintKey identifies one blueprint variant for valuation.
// Pooled copy medians across ME/TE use ME = -1 and TE = -1.
// Researched originals use IsCopy = false, Runs = 0, ME >= 0, TE >= 0.
type BlueprintKey struct {
	TypeID int32
	IsCopy bool
	Runs   int32
	ME     int16
	TE     int16
}

// BlueprintPriceRow is one stored variant price from market_blueprint_prices.
type BlueprintPriceRow struct {
	Key        BlueprintKey
	Price      float64
	Samples    int
	Evidence   string // EvidenceConfirmedSale | EvidenceLikelySale | EvidenceAskOnly
	ComputedAt time.Time
}

// BlueprintFormulaInput holds precomputed per-type inputs from
// blueprint_formula_inputs so EstimateBlueprintFormula runs in O(1).
type BlueprintFormulaInput struct {
	TypeID           int32
	BPClass          string // BPClassT1BPO | BPClassT2Invented | BPClassDropMargin | BPClassNone
	BPOPrice         float64
	MaxRuns          int32
	CopyTimeSec      int64
	ResMETimeSec     int64
	ResTETimeSec     int64
	EIV              float64
	ProductNetMargin float64
	ProductLiquid    bool
	InvExpectedCost  float64
	InvBaseRuns      int32
	UpdatedAt        time.Time
}

// BookWalkResult is the exact execution outcome of walking a quantity
// against a sorted, filtered live order book side.
type BookWalkResult struct {
	RequestedQty   int64
	FilledQty      int64
	UnfilledQty    int64
	TotalISK       float64
	AvgUnitPrice   float64
	BestUnitPrice  float64
	WorstUnitPrice float64
	SlippagePct    float64 // Non-negative worsening vs BestUnitPrice
	OrdersUsed     int     // Distinct orders consumed during the walk
}

// DailyPricePoint is one daily row emitted for market_item_price_daily
// during cold-start history backfill.
type DailyPricePoint struct {
	PriceDate   time.Time
	RegionID    int32
	TypeID      int32
	Buy         float64
	Sell        float64
	Mark        float64
	HMid        float64
	FlowAlpha   float64
	DailyVolume float64
	Confidence  string
	Source      string
}
