package app

// ---------------------------------------------------------------------------
// The appraisal core: one pricing service for anything made of
// item lines, built for the public contract search and consumed
// unchanged by whatever prices lines next (the standalone
// appraisal tool is the named second consumer). It lives in
// core on purpose: core owns every pricing input -- the swept
// region rows and books, the stored true values, the labeled
// Fuzzwork fallback -- and the service must outlive any one
// feature, so it carries no contract fields: callers pass lines
// in, totals come out (module.AppraisalLine / module.Appraisal).
//
// Every line prices through the unified pricing store (GetItemPrices)
// in this order, from stored data only:
//  1. regional microstructure clamped price (Layer 1+2+3);
//  2. The Forge hub microstructure reference;
//  3. stored contract history (true_values est_sell, abyssal rolls,
//     blueprint copy and researched original medians);
//  4. outside aggregate fallback (Fuzzwork, 48h expiry, provenance shown);
//  5. stale own row with age, or stored build cost, then unpriced.
//     CCP's guide average is banned as a price source and is never used.
//
// Buy mode walks the buy orders (instant sale), sell mode walks the
// sell orders when CostToBuy is requested, mark uses flow-neutral fair
// mark, and split averages clamped sell and buy via pricing.WalkBook.
//
// Abyssal (mutaplasmid) lines are the one step ahead of the
// order: a line carrying a singleton item id with a stored
// abyssal estimate (schema 057, computed from its rolls by
// the scoring pass in abyssal.go) prices at that estimate,
// tier "abyssal". A mutated line without a stored estimate
// falls through the order on its mutated type -- no market
// exists for it, so it lands unpriced, an honest gap.
//
// Blueprint copies and researched originals price through
// GetBlueprintPrices (schema 211: market_blueprint_prices
// evidence medians, concave/linear runs scaling, and
// formula estimates). An unresearched original blueprint
// line is an ordinary market item and follows the standard
// ItemPrice order unchanged.
// ---------------------------------------------------------------------------

import (
	"context"
	"database/sql"
	"fmt"
	"math"
	"strings"
	"time"

	"evesynapse/internal/app/module"
	db "evesynapse/internal/db/sqlc"
	"evesynapse/internal/esi"
	"evesynapse/internal/logging"
	"evesynapse/internal/pricing"
)

// appraisalRefreshAge is how old a stored appraisal may get
// before the pass reprices it: at 3h, ~50k live stored contracts
// need ~280 appraisals/min, well under the 400/min batch cap so
// the queue drains cleanly inside the window.
const appraisalRefreshAge = 3 * time.Hour

// appraisalBatchPerCycle caps one appraisal pass: the first
// pass over a full corpus drains over a few cycles in
// contract_id order instead of holding the worker.
const appraisalBatchPerCycle = 400

// appraisalBudgetPerCycle is the wall-clock budget of one
// appraisal pass: a due slice that outgrows it stays partly
// due for the next cycle instead of stretching this one.
const appraisalBudgetPerCycle = 20 * time.Second

// blueprintKeyForAppraisalLine builds a pricing.BlueprintKey for a copy or
// researched original line; returns false for ordinary items and unresearched BPOs.
func blueprintKeyForAppraisalLine(ln module.AppraisalLine) (pricing.BlueprintKey, bool) {
	if ln.BlueprintCopy {
		var runs int32
		if ln.Runs > 0 {
			runs = int32(min(ln.Runs, int64(math.MaxInt32)))
		}
		return pricing.BlueprintKey{
			TypeID: int32(ln.TypeID),
			IsCopy: true,
			Runs:   runs,
			ME:     int16(ln.MaterialEfficiency),
			TE:     int16(ln.TimeEfficiency),
		}, true
	}
	if ln.MaterialEfficiency > 0 || ln.TimeEfficiency > 0 {
		return pricing.BlueprintKey{
			TypeID: int32(ln.TypeID),
			IsCopy: false,
			Runs:   0,
			ME:     int16(ln.MaterialEfficiency),
			TE:     int16(ln.TimeEfficiency),
		}, true
	}
	return pricing.BlueprintKey{}, false
}

// AppraiseLines prices a line list at flow-neutral Mark in The Forge from
// precomputed market_item_prices (plus per-instance abyssal, BPC, and
// researched BPO resolvers).
func (app *Application) AppraiseLines(ctx context.Context, lines []module.AppraisalLine) (module.Appraisal, error) {
	return app.AppraiseLinesWithBasis(ctx, lines, module.AppraisalBasis{Mode: module.AppraisalModeMark})
}

// SellOrderDepth implements module.Deps: the sell side of typeIDs'
// books in regionID, lowest price first (held book in memory or
// stored top orders in market_book_orders).
func (app *Application) SellOrderDepth(ctx context.Context, regionID int64, typeIDs []int64) (map[int64][]module.BookLevel, error) {
	books, err := app.loadPricingBookSlices(ctx, regionID, typeIDs, false)
	if err != nil {
		return nil, err
	}
	out := make(map[int64][]module.BookLevel, len(books))
	for id, bk := range books {
		levels := make([]module.BookLevel, 0, len(bk.orders))
		for _, o := range bk.orders {
			if o.Price > 0 && o.VolumeRemain > 0 {
				levels = append(levels, module.BookLevel{Price: o.Price, Volume: o.VolumeRemain})
			}
		}
		if len(levels) > 0 {
			out[id] = levels
		}
	}
	return out, nil
}

// AppraiseLinesWithBasis is AppraiseLines under a
// user-selected basis: the engine's prices at the hub region speak
// in the chosen mode (estimated value, fill buy, fill sell or their
// split), and the percent modifier is applied on top of every priced
// line. A hub with no engine price for a type never borrows another
// hub's: the line falls through
// the remaining tiers for that hub or stays unpriced. The one
// exception is not another hub at all: a type whose market
// lives on ESI's global market (PLEX) has no hub book to
// borrow -- the global book IS its market at every hub, so a
// type with no stat at the basis region and a stat at the
// global region prices from the global row, at the own-swept
// tier, the row's own updated_at governing its freshness.
func (app *Application) AppraiseLinesWithBasis(ctx context.Context, lines []module.AppraisalLine, basis module.AppraisalBasis) (module.Appraisal, error) {
	regionID := basis.RegionID
	if regionID == 0 {
		regionID = defaultMarketRegion
	}
	mode := basis.Mode
	switch mode {
	case module.AppraisalModeBuy, module.AppraisalModeSplit, module.AppraisalModeMark, module.AppraisalModeSell:
	default:
		mode = module.AppraisalModeMark
	}
	pct := basis.Percent
	if pct == 0 {
		pct = 100
	}
	out := module.Appraisal{Lines: make([]module.AppraisedLine, 0, len(lines))}
	if len(lines) == 0 {
		return out, nil
	}
	typeIDs := make([]int64, 0, len(lines))
	seen := make(map[int64]bool, len(lines))
	var bpKeys []pricing.BlueprintKey
	for _, ln := range lines {
		if bk, isBP := blueprintKeyForAppraisalLine(ln); isBP {
			bpKeys = append(bpKeys, bk)
			continue
		}
		if !seen[ln.TypeID] {
			seen[ln.TypeID] = true
			typeIDs = append(typeIDs, ln.TypeID)
		}
	}
	itemPrices, err := app.GetItemPrices(ctx, regionID, typeIDs)
	if err != nil {
		return out, fmt.Errorf("appraisal: %w", err)
	}
	// A trade hub with no engine price of its own never borrows The
	// Forge's (the engine's hub fallback serves regions without a hub):
	// the line falls through the remaining tiers or stays unpriced.
	if _, isHub := marketHubStations[regionID]; isHub && regionID != defaultMarketRegion {
		for id, ip := range itemPrices {
			if ip.Source == pricing.SourceHubMicrostructure {
				delete(itemPrices, id)
			}
		}
	}
	var bpPrices map[pricing.BlueprintKey]pricing.ItemPrice
	if len(bpKeys) > 0 {
		bpPrices, err = app.GetBlueprintPrices(ctx, bpKeys)
		if err != nil {
			return out, fmt.Errorf("appraisal: blueprint prices: %w", err)
		}
	}

	// Load order-book slices when walking is needed (CostToBuy, Buy/Split
	// mode, or Appraisal slippage check when a line's qty exceeds nearby depth).
	var sellBooks, buyBooks map[int64]pricingBookSlice
	// Cost to buy always walks the asks for the quantity.
	needSellBooks := basis.CostToBuy || mode == module.AppraisalModeSell || mode == module.AppraisalModeSplit
	if !needSellBooks && mode == module.AppraisalModeMark {
		for _, ln := range lines {
			if ip, ok := itemPrices[ln.TypeID]; ok && ln.Quantity > pricing.TargetFillDepth(ip.DailyVolume14d) {
				needSellBooks = true
				break
			}
		}
	}
	if needSellBooks {
		sellBooks, err = app.loadPricingBookSlices(ctx, regionID, typeIDs, false)
		if err != nil {
			return out, fmt.Errorf("appraisal: sell books: %w", err)
		}
	}
	if mode == module.AppraisalModeBuy || mode == module.AppraisalModeSplit {
		buyBooks, err = app.loadPricingBookSlices(ctx, regionID, typeIDs, true)
		if err != nil {
			return out, fmt.Errorf("appraisal: buy books: %w", err)
		}
	}
	buyTargets := make(map[int64]pricing.BuyTarget, 2)
	buyTarget := func(srcRegionID int64) pricing.BuyTarget {
		reg := srcRegionID
		if reg == 0 {
			reg = regionID
		}
		if t, ok := buyTargets[reg]; ok {
			return t
		}
		t := app.buyWalkTarget(ctx, reg)
		buyTargets[reg] = t
		return t
	}

	// Stored abyssal estimates for the singleton lines: a
	// mutated item prices from its rolls, not its type.
	itemIDs := make([]int64, 0, len(lines))
	seenItem := make(map[int64]bool, len(lines))
	for _, ln := range lines {
		if ln.ItemID > 0 && !seenItem[ln.ItemID] {
			seenItem[ln.ItemID] = true
			itemIDs = append(itemIDs, ln.ItemID)
		}
	}
	abyssalByItem := map[int64]*db.AbyssalItem{}
	if len(itemIDs) > 0 {
		abRows, err := app.queries.ListAbyssalItemsByIDs(ctx, itemIDs)
		if err != nil {
			return out, fmt.Errorf("appraisal: abyssal estimates: %w", err)
		}
		for i := range abRows {
			if abRows[i].EstValue.Valid {
				abyssalByItem[abRows[i].ItemID] = &abRows[i]
			}
		}
	}

	var tvMap map[int64]db.TrueValue
	tvLoaded := false
	for _, ln := range lines {
		al := module.AppraisedLine{
			TypeID: ln.TypeID, Quantity: ln.Quantity, ItemID: ln.ItemID,
			Included: ln.Included, Tier: module.AppraisalTierUnpriced,
		}
		bk, isBP := blueprintKeyForAppraisalLine(ln)
		researched := isBP && !ln.BlueprintCopy
		if isBP {
			if bp, ok := bpPrices[bk]; ok {
				u := bp.Mark
				al.UnitPrice = u
				al.LineValue = u * float64(ln.Quantity)
				al.AsOf = bp.UpdatedAt
				al.Priced = true
				al.SampleCount = int64(bp.Samples)
				al.EstimateBasis = bp.Note
				al.SellPrice = bp.Mark
				al.MarkPrice = bp.Mark
				al.Source = bp.Source
				al.Confidence = bp.Confidence
				al.Evidence = bp.Evidence
				switch bp.Source {
				case pricing.SourceBlueprintMedian:
					if ln.BlueprintCopy {
						al.Tier = module.AppraisalTierCopyMedian
					} else {
						al.Tier = module.AppraisalTierResearchMedian
					}
				case pricing.SourceBlueprintRunsEstimate:
					al.Tier = module.AppraisalTierCopyRunsEstimate
				default:
					al.Tier = module.AppraisalTierBlueprintFormula
				}
			} else if researched {
				al.ResearchUnmatched = true
			}
		} else if ab, ok := abyssalByItem[ln.ItemID]; ok && ln.ItemID > 0 {
			al.UnitPrice = ab.EstValue.Float64
			al.LineValue = al.UnitPrice * float64(ln.Quantity)
			al.Tier = module.AppraisalTierAbyssal
			al.AsOf = ab.ScoredAt.Time
			al.Priced = true
			al.SellPrice = ab.EstValue.Float64
			al.MarkPrice = ab.EstValue.Float64
			al.Source = pricing.SourceContractHistory
			al.Confidence = pricing.ConfidenceFallback
			al.Evidence = pricing.EvidenceEstimate
		} else if ip, hasIP := itemPrices[ln.TypeID]; hasIP || len(sellBooks[ln.TypeID].orders) > 0 || len(buyBooks[ln.TypeID].orders) > 0 {
			if hasIP {
				// The executable prices at the hub (Bid, Ask), never the
				// blended references.
				al.BuyPrice = ip.Bid
				al.SellPrice = ip.Ask
				al.MarkPrice = ip.Mark
				al.RawBestBuy = ip.RawBestBuy
				al.RawBestSell = ip.RawBestSell
				al.FlowAlpha = ip.FlowAlpha
				al.Confidence = ip.Confidence
				al.Source = ip.Source
				if int64(ip.RegionID) != 0 && int64(ip.RegionID) != regionID {
					al.SourceRegionID = int64(ip.RegionID)
				}
			}
			qty := max(ln.Quantity, 1)
			formatWalkNote := func(w pricing.BookWalkResult, sl pricingBookSlice, isBuy bool) string {
				if w.FilledQty == 0 {
					return ""
				}
				word := "sell order"
				if isBuy {
					word = "buy order"
				}
				if w.OrdersUsed != 1 {
					word += "s"
				}
				if w.UnfilledQty == 0 {
					base := fmt.Sprintf("Filled across %d %s", w.OrdersUsed, word)
					if w.SlippagePct > 0.02 {
						base += fmt.Sprintf(" (%.1f%% depth slippage)", w.SlippagePct*100)
					}
					return base
				}
				across := fmt.Sprintf("%d %s", w.OrdersUsed, word)
				if sl.storedCap && len(sl.orders) >= storedBookDepth {
					across = fmt.Sprintf("top %d stored %s", w.OrdersUsed, word)
				}
				rest := "unfilled"
				if !isBuy && w.WorstUnitPrice > 0 {
					rest = "more priced at the highest sell, " + esi.FormatISK(w.WorstUnitPrice) + " ISK"
				}
				return fmt.Sprintf("Partial fill: %s of %s units filled across %s (%s ISK avg on filled); %s %s",
					esi.FormatInt(w.FilledQty), esi.FormatInt(w.RequestedQty), across, esi.FormatISK(w.AvgUnitPrice), esi.FormatInt(w.UnfilledQty), rest)
			}

			switch {
			case hasIP && ip.NoMarket:
				// No real market (the engine's one rule): every mode
				// prices the estimated value, the true value where the
				// contracts give one. The hub's lowball bids and stray
				// asks are not its price; they ride as a note.
				if ip.Mark > 0 {
					al.UnitPrice = ip.Mark
					al.LineValue = ip.Mark * float64(ln.Quantity)
					al.Tier = pricingTierForItemPrice(ip, module.AppraisalModeMark)
					al.AsOf = ip.UpdatedAt
					al.Priced = true
				}
				al.DepthNote = pricing.BookNote(ip.BidBest, ip.AskBest)
			case basis.CostToBuy || mode == module.AppraisalModeSell:
				// Cost to buy: walk the hub's sell orders for the
				// quantity. A thin joke ask far above the value is not
				// what the item costs: the value stands instead.
				sl := sellBooks[ln.TypeID]
				noMarket := hasIP && pricing.IsAskSpike(ip)
				var w pricing.BookWalkResult
				var total float64
				if !noMarket {
					w, total = pricing.WalkBookWithFallback(sl.orders, "sell", qty, ip.Mark, buyTarget(sl.sourceRegionID))
				}
				if w.FilledQty > 0 {
					al.UnitPrice = total / float64(qty)
					al.LineValue = al.UnitPrice * float64(ln.Quantity)
					al.Tier = module.AppraisalTierSellDepth
					al.AsOf = sl.asOf
					al.Priced = true
					al.SlippagePct = w.SlippagePct
					al.DepthNote = formatWalkNote(w, sl, false)
					if sl.sourceRegionID != 0 && sl.sourceRegionID != regionID {
						al.SourceRegionID = sl.sourceRegionID
					}
				} else if hasIP && !noMarket && ip.Ask > 0 {
					// No book read for the type here: the engine's
					// depth-weighted Ask at the hub.
					al.UnitPrice = ip.Ask
					al.LineValue = ip.Ask * float64(ln.Quantity)
					al.Tier = pricingTierForItemPrice(ip, module.AppraisalModeSell)
					al.AsOf = ip.UpdatedAt
					al.Priced = true
				} else if hasIP && ip.Mark > 0 {
					al.UnitPrice = ip.Mark
					al.LineValue = ip.Mark * float64(ln.Quantity)
					al.Tier = pricingTierForItemPrice(ip, module.AppraisalModeMark)
					al.AsOf = ip.UpdatedAt
					al.Priced = true
					al.DepthNote = "Nothing on sale at the hub: estimated value"
					if noMarket {
						al.DepthNote = pricing.JoinNotes("Joke ask at the hub: estimated value", pricing.BookNote(0, ip.AskBest))
					}
				}
			case mode == module.AppraisalModeBuy:
				sl := buyBooks[ln.TypeID]
				w := pricing.WalkBook(sl.orders, "buy", qty, buyTarget(sl.sourceRegionID))
				if w.FilledQty > 0 {
					al.LineValue = w.TotalISK
					if ln.Quantity > 0 {
						al.UnitPrice = w.TotalISK / float64(ln.Quantity)
					} else {
						al.UnitPrice = w.AvgUnitPrice
					}
					al.Tier = module.AppraisalTierBuyDepth
					al.AsOf = sl.asOf
					al.Priced = true
					al.SlippagePct = w.SlippagePct
					al.DepthNote = formatWalkNote(w, sl, true)
					if sl.sourceRegionID != 0 && sl.sourceRegionID != regionID {
						al.SourceRegionID = sl.sourceRegionID
					}
				} else if hasIP && len(sl.orders) == 0 && ip.Bid > 0 {
					// No book read for the type here: the engine's
					// instant-sale price at the hub.
					al.UnitPrice = ip.Bid
					al.LineValue = ip.Bid * float64(ln.Quantity)
					al.Tier = pricingTierForItemPrice(ip, module.AppraisalModeBuy)
					al.AsOf = ip.UpdatedAt
					al.Priced = true
				} else if hasIP && ip.Mark > 0 {
					// Nothing to sell into at the hub: the line takes its
					// estimated value, labeled, rather than no price.
					al.UnitPrice = ip.Mark
					al.LineValue = ip.Mark * float64(ln.Quantity)
					al.Tier = pricingTierForItemPrice(ip, module.AppraisalModeMark)
					al.AsOf = ip.UpdatedAt
					al.Priced = true
					al.DepthNote = "No usable buy orders at the hub: estimated value"
				}
			case mode == module.AppraisalModeSplit:
				// Halfway between what buying the quantity costs (the
				// walked sell orders, or the value where the hub has no
				// real market) and what selling it fetches (the walked
				// buy orders).
				// With no book read for the type, each side takes the
				// engine's hub price (Ask, Bid), as the other modes do.
				var sellU, buyU float64
				noMarket := hasIP && pricing.IsAskSpike(ip)
				if ss := sellBooks[ln.TypeID]; !noMarket {
					if w := pricing.WalkBook(ss.orders, "sell", qty, buyTarget(ss.sourceRegionID)); w.FilledQty > 0 {
						sellU = w.AvgUnitPrice
					} else if hasIP && len(ss.orders) == 0 {
						sellU = ip.Ask
					}
				}
				if sellU <= 0 && hasIP {
					sellU = ip.Mark
				}
				sl := buyBooks[ln.TypeID]
				if w := pricing.WalkBook(sl.orders, "buy", qty, buyTarget(sl.sourceRegionID)); w.FilledQty > 0 {
					buyU = w.AvgUnitPrice
					al.SlippagePct = w.SlippagePct
					al.DepthNote = formatWalkNote(w, sl, true)
				} else if hasIP && len(sl.orders) == 0 {
					buyU = ip.Bid
				}
				switch {
				case sellU > 0 && buyU > 0:
					al.UnitPrice = (sellU + buyU) / 2.0
					al.Tier = module.AppraisalTierOwnSplit
					if ip.Source == pricing.SourceOutsideFallback {
						al.Tier = module.AppraisalTierOwnFallbackSplit
					} else if ip.Source == pricing.SourceBuildCost {
						al.Tier = module.AppraisalTierBuildCost
					}
					al.Priced = true
				case sellU > 0:
					al.UnitPrice = sellU
					al.Tier = pricingTierForItemPrice(ip, module.AppraisalModeSell)
					al.Priced = true
				case buyU > 0:
					al.UnitPrice = buyU
					al.Tier = pricingTierForItemPrice(ip, module.AppraisalModeBuy)
					al.Priced = true
				}
				if al.Priced {
					al.LineValue = al.UnitPrice * float64(ln.Quantity)
					al.AsOf = ip.UpdatedAt
				}
			default: // AppraisalModeMark: the estimated value
				u := ip.Mark
				if u > 0 {
					al.UnitPrice = u
					al.LineValue = u * float64(ln.Quantity)
					al.Tier = pricingTierForItemPrice(ip, module.AppraisalModeMark)
					al.AsOf = ip.UpdatedAt
					al.Priced = true
					if sl := sellBooks[ln.TypeID]; len(sl.orders) > 0 && qty > pricing.TargetFillDepth(ip.DailyVolume14d) {
						w := pricing.WalkBook(sl.orders, "sell", qty, buyTarget(sl.sourceRegionID))
						al.SlippagePct = w.SlippagePct
						al.DepthNote = formatWalkNote(w, sl, false)
					}
				}
			}
			// The engine's word on the value (no real market and what it
			// rests on, an NPC seed, trades standing in for an empty
			// book) leads the line's note in every mode.
			if hasIP && al.Priced {
				al.DepthNote = pricing.JoinNotes(pricing.ValueNote(ip), al.DepthNote)
			}
		}
		if al.Priced && (al.Tier == module.AppraisalTierEstimate || (al.Tier == module.AppraisalTierOwnSplit && al.Source == pricing.SourceContractHistory)) {
			if !tvLoaded {
				tvMap = app.storedTrueValues(ctx)
				tvLoaded = true
			}
			if tv, ok := tvMap[al.TypeID]; ok {
				if tv.SellSamples >= 2 {
					al.SampleCount = tv.SellSamples
					// The engine's no-market note already names the
					// contract basis; the line says it once.
					if !strings.HasPrefix(al.DepthNote, pricing.NoMarketNote) {
						al.EstimateBasis = trueValueBasis(tv)
					}
				}
				al.Evidence = tvEvidenceLevel(tv.SellSource)
			} else {
				al.Evidence = pricing.EvidenceEstimate
			}
		} else if al.Priced && al.Evidence == "" {
			switch al.Tier {
			case module.AppraisalTierSellDepth, module.AppraisalTierBuyDepth,
				module.AppraisalTierWorth, module.AppraisalTierFillBuy, module.AppraisalTierFillSell,
				module.AppraisalTierRetiredTypical, module.AppraisalTierRetiredTypicalBuy,
				module.AppraisalTierRetiredTypicalSplit, module.AppraisalTierRetiredTypicalSplitSell,
				module.AppraisalTierRetiredTypicalSplitBuy, module.AppraisalTierOwnSplit:
				al.Evidence = pricing.EvidenceOrderBook
			default:
				al.Evidence = pricing.EvidenceEstimate
			}
		}
		if al.Priced && pct != 100 {
			al.UnitPrice *= pct / 100
			al.LineValue = al.UnitPrice * float64(ln.Quantity)
		}
		if ln.Included {
			out.OfferedLines++
			out.OfferedValue += al.LineValue
			if al.Priced {
				out.PricedOffered++
			}
		} else {
			out.WantedLines++
			out.WantValue += al.LineValue
			if al.Priced {
				out.PricedWanted++
			}
		}
		out.Lines = append(out.Lines, al)
	}
	return out, nil
}

// appraisalTierMix stamps what a contract's appraisal is made
// of: the count of priced lines per tier, in house-order
// sequence ("sell_depth:4,fallback:1"), empty when nothing
// priced. The detail page words it for readers.
func appraisalTierMix(lines []module.AppraisedLine) string {
	counts := map[string]int{}
	for _, ln := range lines {
		if ln.Priced {
			counts[ln.Tier]++
		}
	}
	var parts []string
	for _, tier := range []string{module.AppraisalTierWorth, module.AppraisalTierFillBuy, module.AppraisalTierFillSell, module.AppraisalTierRetiredTypical, module.AppraisalTierRetiredTypicalBuy, module.AppraisalTierRetiredTypicalSplit, module.AppraisalTierRetiredTypicalSplitSell, module.AppraisalTierRetiredTypicalSplitBuy, module.AppraisalTierBuyDepth, module.AppraisalTierSellDepth, module.AppraisalTierEstimate, module.AppraisalTierAbyssal, module.AppraisalTierCopyMedian, module.AppraisalTierCopyRunsEstimate, module.AppraisalTierResearchMedian, module.AppraisalTierBlueprintFormula, module.AppraisalTierOwnSplit, module.AppraisalTierFallback, module.AppraisalTierOwnFallbackSplit} {
		if n := counts[tier]; n > 0 {
			parts = append(parts, fmt.Sprintf("%s:%d", tier, n))
		}
	}
	return strings.Join(parts, ",")
}

// appraisalDealRatio is a contract's effective cost over
// what its offered items cost to buy now (res is the
// CostToBuy appraisal), and it exists only under full
// coverage on both sides: a ratio over a partial appraisal
// would be a lie of precision, so partial coverage stores no
// ratio and never flags. The cost is what the buyer hands
// over. Exchanges ask their price plus the wanted side --
// the items the buyer must give up, valued through the same
// pricing order as the offered side -- because the ISK alone
// is not the price of a barter: a 1-ISK ask wanting 499 PLEX
// is not a giveaway, and a wanted side that did not fully
// price leaves the cost unknowable, so it gates exactly like
// the offered side. Auctions ask their buyout (an auction
// without one has no ask to judge) and have no wanted side;
// couriers carry no contents value to judge against.
func appraisalDealRatio(contract db.PubContract, res module.Appraisal) (float64, bool) {
	if res.OfferedLines == 0 || res.PricedOffered < res.OfferedLines || res.OfferedValue <= 0 {
		return 0, false
	}
	switch contract.Type {
	case "item_exchange":
		if res.PricedWanted < res.WantedLines {
			return 0, false
		}
		cost := contract.Price + res.WantValue
		if cost <= 0 {
			return 0, false
		}
		return cost / res.OfferedValue, true
	case "auction":
		if contract.Buyout <= 0 {
			return 0, false
		}
		return contract.Buyout / res.OfferedValue, true
	}
	return 0, false
}

// appraisePublicContractsWithin is the pass with a wall-clock
// budget: a positive budget stops the pass once it is spent,
// between contracts, and what is left stays due for the next
// cycle. A zero budget prices the whole due slice.
func (app *Application) appraisePublicContractsWithin(ctx context.Context, budget time.Duration) int {
	now := time.Now().UTC()
	ids, err := app.queries.ListPublicContractsDueAppraisal(ctx, db.ListPublicContractsDueAppraisalParams{
		Cutoff: now.Add(-appraisalRefreshAge), MaxRows: appraisalBatchPerCycle,
	})
	if err != nil {
		logging.Errorf("worker: appraisal: list due: %v", err)
		return 0
	}
	done := 0
	for _, id := range ids {
		if ctx.Err() != nil {
			break
		}
		if budget > 0 && time.Since(now) >= budget {
			break
		}
		if err := app.appraiseOnePublicContract(ctx, id, now); err != nil {
			logging.Errorf("worker: appraisal: contract %d: %v", id, err)
			continue
		}
		done++
	}
	return done
}

// appraiseOnePublicContract prices one contract's stored lines
// and stamps the results. The contract row's totals cover the
// offered side's coverage (priced_lines/total_lines); the
// wanted side's coverage lives on its lines, where the detail
// page reads it, and in the Appraisal result the ratio gates
// on before it will speak.
func (app *Application) appraiseOnePublicContract(ctx context.Context, contractID int64, now time.Time) error {
	contract, err := app.queries.GetPublicContract(ctx, contractID)
	if err != nil {
		return fmt.Errorf("read contract: %w", err)
	}
	items, err := app.queries.ListPublicContractItems(ctx, contractID)
	if err != nil {
		return fmt.Errorf("read items: %w", err)
	}
	lines := make([]module.AppraisalLine, 0, len(items))
	for _, it := range items {
		ln := module.AppraisalLine{
			TypeID: it.TypeID, Quantity: it.Quantity, Included: it.IsIncluded,
		}
		if it.ItemID.Valid {
			ln.ItemID = it.ItemID.Int64
		}
		// Blueprint facts ride to the core: a copy without them
		// would price at its original's figure, and a researched
		// original at the unresearched market price.
		if it.IsBlueprintCopy {
			ln.BlueprintCopy = true
			if it.Runs.Valid {
				ln.Runs = it.Runs.Int64
			}
		}
		if it.MaterialEfficiency.Valid {
			ln.MaterialEfficiency = it.MaterialEfficiency.Int64
		}
		if it.TimeEfficiency.Valid {
			ln.TimeEfficiency = it.TimeEfficiency.Int64
		}
		lines = append(lines, ln)
	}
	res, err := app.AppraiseLines(ctx, lines)
	if err != nil {
		return err
	}
	cost, err := app.AppraiseLinesWithBasis(ctx, lines, module.AppraisalBasis{
		RegionID: module.TheForgeRegionID, Mode: module.AppraisalModeSell, Percent: 100, CostToBuy: true,
	})
	if err != nil {
		return err
	}
	buyFloor, err := app.AppraiseLinesWithBasis(ctx, lines, module.AppraisalBasis{
		RegionID: module.TheForgeRegionID, Mode: module.AppraisalModeBuy, Percent: 100,
	})
	if err != nil {
		return err
	}

	tx, err := app.pool.Begin(ctx)
	if err != nil {
		return fmt.Errorf("begin appraisal store: %w", err)
	}
	defer tx.Rollback(ctx)
	q := db.New(tx)
	linesP := db.UpdatePublicContractItemAppraisalsParams{
		RecordIds:  make([]int64, len(items)),
		Priced:     make([]bool, len(items)),
		UnitPrices: make([]float64, len(items)),
		LineValues: make([]float64, len(items)),
		PriceAsofs: make([]time.Time, len(items)),
		PriceTiers: make([]string, len(items)),
	}
	for i, it := range items {
		al := res.Lines[i]
		linesP.RecordIds[i], linesP.PriceTiers[i] = it.RecordID, al.Tier
		if al.Priced {
			linesP.Priced[i] = true
			linesP.UnitPrices[i], linesP.LineValues[i], linesP.PriceAsofs[i] = al.UnitPrice, al.LineValue, al.AsOf
		}
	}
	if len(items) > 0 {
		if err := q.UpdatePublicContractItemAppraisals(ctx, linesP); err != nil {
			return fmt.Errorf("store %d lines: %w", len(items), err)
		}
	}
	// Deal score compares the ask against the cost to buy the same items
	// on the market (cost: walked sell orders, or the estimated value
	// where there is no real market; Nate 2026-12-03); buyFloor records
	// what they sell for now beside it. Deal evidence is the weakest
	// pricing evidence rank across the priced lines (included + wanted).
	// Abyssal lines never weaken it: a contract whose only priced lines
	// are abyssal is an abyssal deal.
	ratio, hasRatio := appraisalDealRatio(contract, cost)
	dealEvidence := ""
	if hasRatio {
		abyssal := false
		for _, al := range res.Lines {
			if !al.Priced {
				continue
			}
			if al.Tier == module.AppraisalTierAbyssal {
				abyssal = true
				continue
			}
			dealEvidence = pricing.WeakestEvidence(dealEvidence, al.Evidence)
		}
		switch {
		case dealEvidence != "":
		case abyssal:
			dealEvidence = pricing.DealEvidenceAbyssal
		default:
			dealEvidence = pricing.EvidenceEstimate
		}
	}
	params := db.UpdatePublicContractAppraisalParams{
		ContractID: contractID, OfferedValue: res.OfferedValue, WantValue: res.WantValue,
		OfferedCost: cost.OfferedValue, WantCost: cost.WantValue,
		OfferedBuy: buyFloor.OfferedValue, WantBuy: buyFloor.WantValue,
		DealEvidence: dealEvidence,
		PricedLines:  int64(res.PricedOffered), TotalLines: int64(res.OfferedLines),
		TierMix: appraisalTierMix(res.Lines), PricedAt: now,
	}
	if hasRatio {
		params.DealRatio = sql.NullFloat64{Float64: ratio, Valid: true}
	}
	if err := q.UpdatePublicContractAppraisal(ctx, params); err != nil {
		return fmt.Errorf("store contract appraisal: %w", err)
	}
	return tx.Commit(ctx)
}
