// Package marketwire is the market API's wire format, version 1: the
// JSON shapes /api/market/v1 answers with. They live apart from the
// app so the format is one versioned contract, changed deliberately,
// and so anything else that moves the same figures (a client, or a
// future instance-to-instance kind) can share the types rather than
// re-describe them.
//
// Every price carries its provenance: the tier that spoke (our own
// swept order book, our stored estimate, the labeled outside
// fallback, a contract-corpus median, an abyssal estimate) and when
// that figure was current. A missing price is absent, never zero.
package marketwire

import "time"

// Version is the format version this package describes.
const Version = 1

// Envelope wraps every successful answer.
type Envelope struct {
	Data any  `json:"data"`
	Meta Meta `json:"meta"`
}

// Meta says where and when an answer came from.
type Meta struct {
	Version     int       `json:"version"`
	GeneratedAt time.Time `json:"generated_at"`
	Notes       []string  `json:"notes,omitempty"`
}

// Error is the body of every refusal.
type Error struct {
	Error ErrorBody `json:"error"`
}

// ErrorBody names a refusal: a stable code and a sentence.
type ErrorBody struct {
	Code    string `json:"code"`
	Message string `json:"message"`
}

// Price is one resolved price and its provenance.
type Price struct {
	Value float64   `json:"value"`
	Tier  string    `json:"tier"`
	AsOf  time.Time `json:"as_of"`
	// SourceRegionID is set when a different region's book spoke
	// (a global-market type priced at a hub).
	SourceRegionID int64 `json:"source_region_id,omitempty"`
}

// BookSide is one side of the book: the hub's best order and the
// average price over a typical fill walking from it (the engine's
// AskBest and Ask on sell orders, BidBest and Bid on buy orders), the
// units and orders within 5% of the best at the hub, and the orders and
// units on that side across the whole region from our sweep.
type BookSide struct {
	Best       float64 `json:"best"`
	Fill       float64 `json:"fill"`
	NearUnits  int64   `json:"near_units"`
	NearOrders int64   `json:"near_orders"`
	Orders     int64   `json:"orders"`
	Units      int64   `json:"units"`
}

// Trend is the stored trend figures of a type in a region: the
// unconstrained estimated value's change against its daily close 1, 7
// and 30 days back, the hub best ask/bid changes over the same windows,
// the 30-day volatility (log returns of the daily traded average, else
// of daily value closes), the unit-weighted 7 and 30-day traded
// averages (VWAP) and their trend (ma_trend_pct), and the trend signal
// against the unconstrained value anchor. Nil members had no comparison.
type Trend struct {
	ValueChange1d   *float64 `json:"value_change_1d_pct,omitempty"`
	ValueChange7d   *float64 `json:"value_change_7d_pct,omitempty"`
	ValueChange30d  *float64 `json:"value_change_30d_pct,omitempty"`
	AskChange1d     *float64 `json:"ask_change_1d_pct,omitempty"`
	AskChange7d     *float64 `json:"ask_change_7d_pct,omitempty"`
	AskChange30d    *float64 `json:"ask_change_30d_pct,omitempty"`
	BidChange1d     *float64 `json:"bid_change_1d_pct,omitempty"`
	BidChange7d     *float64 `json:"bid_change_7d_pct,omitempty"`
	BidChange30d    *float64 `json:"bid_change_30d_pct,omitempty"`
	Volatility30d   *float64 `json:"volatility_30d_pct,omitempty"`
	MATrendPct      *float64 `json:"ma_trend_pct,omitempty"`
	HoldDays        int64    `json:"mover_hold_days,omitempty"`
	Signal          string   `json:"signal,omitempty"`
	VsValuePct      *float64 `json:"vs_value_pct,omitempty"`
	ValueBandPct    *float64 `json:"value_band_pct,omitempty"`
	TradedAvg7d     float64  `json:"traded_avg_7d,omitempty"`
	TradedAvg30d    float64  `json:"traded_avg_30d,omitempty"`
	HistoryDays     int64    `json:"history_days"`
	TradedPerDay30d float64  `json:"traded_per_day_30d"`
}

// TypePrice is one type's prices in one region. Sell is what buying a
// typical order costs now and Buy what selling one fetches now, both at
// the region's hub (The Forge: Jita): the depth median of
// the hub's usable orders over the fill target. BestSell and BestBuy
// are the hub's best orders, RawBest* the whole region's. Mark is the
// estimated value held inside [BestBuy, BestSell]; MarkUnconstrained is
// the estimated value before that live hub spread clamp (used by Trends).
type TypePrice struct {
	TypeID            int64   `json:"type_id"`
	RegionID          int64   `json:"region_id"`
	Sell              *Price  `json:"sell,omitempty"`
	Buy               *Price  `json:"buy,omitempty"`
	Mark              *Price  `json:"mark,omitempty"`
	MarkUnconstrained *Price  `json:"mark_unconstrained,omitempty"`
	BestSell          float64 `json:"best_sell,omitempty"`
	BestBuy           float64 `json:"best_buy,omitempty"`
	RawBestBuy        float64 `json:"raw_best_buy,omitempty"`
	RawBestSell       float64 `json:"raw_best_sell,omitempty"`
	FlowAlpha         float64 `json:"flow_alpha"`
	DailyVolume14d    float64 `json:"daily_volume_14d,omitempty"`
	Confidence        string  `json:"confidence,omitempty"`
	Source            string  `json:"source,omitempty"`
	Evidence          string  `json:"evidence,omitempty"`
	Samples           int     `json:"samples,omitempty"`
	NoMarket          bool    `json:"no_market,omitempty"`
	Seeded            bool    `json:"seeded,omitempty"`
	BuySideEmpty      bool    `json:"buy_side_empty,omitempty"`
	// The swept book behind the price, when our sweep covers the
	// region; absent when the price came from elsewhere.
	BookSell *BookSide `json:"book_sell,omitempty"`
	BookBuy  *BookSide `json:"book_buy,omitempty"`
	Trend    *Trend    `json:"trend,omitempty"`
	BookAsOf time.Time `json:"book_as_of,omitzero"`
}

// HistoryDay is one stored day of a type in a region: the hub's best
// sell and best buy at the day's last sweep, the estimated value's
// daily close (constrained and unconstrained), and the region's orders
// and units on each side.
type HistoryDay struct {
	Day                string  `json:"day"`
	HubBestSell        float64 `json:"hub_best_sell"`
	HubBestBuy         float64 `json:"hub_best_buy"`
	Value              float64 `json:"value"`
	ValueUnconstrained float64 `json:"value_unconstrained,omitempty"`
	SellOrders         int64   `json:"sell_orders"`
	BuyOrders          int64   `json:"buy_orders"`
	SellUnits          int64   `json:"sell_units"`
	BuyUnits           int64   `json:"buy_units"`
}

// Change is one change feed row.
type Change struct {
	TypeID     int64     `json:"type_id"`
	Day        string    `json:"day"`
	Kind       string    `json:"kind"`
	Before     float64   `json:"before"`
	After      float64   `json:"after"`
	Pct        float64   `json:"pct"`
	DetectedAt time.Time `json:"detected_at"`
}

// AppraiseRequest is the body of POST /appraise.
type AppraiseRequest struct {
	RegionID int64          `json:"region_id,omitempty"`
	Mode     string         `json:"mode,omitempty"` // sell (default), buy, split, mark
	Lines    []AppraiseLine `json:"lines"`
}

// AppraiseLine is one line to price: a type and quantity, and the
// facts that make an item unlike its type: a mutated item's id, a
// blueprint's copy flag, runs and research levels.
type AppraiseLine struct {
	TypeID   int64 `json:"type_id"`
	Quantity int64 `json:"quantity"`
	ItemID   int64 `json:"item_id,omitempty"`
	// Blueprint facts; omit for anything else.
	Copy bool  `json:"copy,omitempty"`
	Runs int64 `json:"runs,omitempty"`
	ME   int64 `json:"me,omitempty"`
	TE   int64 `json:"te,omitempty"`
}

// AppraisedLine is one priced (or unpriced) line.
type AppraisedLine struct {
	TypeID    int64     `json:"type_id"`
	Quantity  int64     `json:"quantity"`
	ItemID    int64     `json:"item_id,omitempty"`
	UnitPrice float64   `json:"unit_price"`
	LineValue float64   `json:"line_value"`
	Priced    bool      `json:"priced"`
	Tier      string    `json:"tier"`
	AsOf      time.Time `json:"as_of,omitzero"`
	// Pending: a mutated item queued for its rolls to be read; ask
	// again in a few minutes.
	Pending bool `json:"pending,omitempty"`
	// ResearchUnmatched: a researched original no research median or
	// formula covers; it is left unpriced, never priced as the base.
	ResearchUnmatched bool  `json:"research_unmatched,omitempty"`
	SourceRegionID    int64 `json:"source_region_id,omitempty"`
}

// Appraisal is the answer to POST /appraise.
type Appraisal struct {
	RegionID    int64           `json:"region_id"`
	Mode        string          `json:"mode"`
	Total       float64         `json:"total"`
	PricedLines int             `json:"priced_lines"`
	Lines       []AppraisedLine `json:"lines"`
}

// Abyssal is one mutated item's stored estimate, or its queue state.
type Abyssal struct {
	ItemID   int64     `json:"item_id"`
	TypeID   int64     `json:"type_id"`
	State    string    `json:"state"` // priced, pending, not_mutated, failed, unpriced
	Estimate float64   `json:"estimate,omitempty"`
	Low      float64   `json:"estimate_low,omitempty"`
	High     float64   `json:"estimate_high,omitempty"`
	Basis    string    `json:"basis,omitempty"`
	Comps    int64     `json:"comparables,omitempty"`
	Score    float64   `json:"score,omitempty"`
	ScoredAt time.Time `json:"scored_at,omitzero"`
}

// KeyStatus is a key's own standing: its quota and today's use.
type KeyStatus struct {
	DailyQuota int64 `json:"daily_quota"`
	UsedToday  int64 `json:"used_today"`
	PerMinute  int   `json:"per_minute"`
	Burst      int   `json:"burst"`
	MaxBatch   int   `json:"max_batch"`
}
