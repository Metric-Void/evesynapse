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
// Blueprint copy lines stand outside the order entirely: a
// copy is not its original, and every type-level figure for
// a blueprint type -- the swept typical, the fallback
// median -- is the ORIGINAL's price, because originals are
// what the market trades. A copy prices only from the
// stored copy medians (schema 061: the median ask of
// single-copy contracts for its type and runs, distilled
// from our own corpus by refreshBlueprintCopyMedians below),
// tier "copy_median", or, when its run count has no median,
// from the type's nearest run counts (tier
// "copy_runs_estimate"), or it is unpriced. An original
// blueprint line is an ordinary line: its typical is the
// right price class and the order applies unchanged.
// ---------------------------------------------------------------------------

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"
	"time"

	"evesynapse/internal/app/module"
	db "evesynapse/internal/db/sqlc"
	"evesynapse/internal/esi"
	"evesynapse/internal/logging"
	"evesynapse/internal/pricing"
	"github.com/jackc/pgx/v5"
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

// copyMedianRefreshAge gates how often blueprint copy and
// researched-original medians recompute from live contracts.
const copyMedianRefreshAge = time.Hour

// copyMedianKeepFor is how long a stored copy or research
// median with no fresh sample is kept (shown with its age)
// before it is deleted.
const copyMedianKeepFor = 30 * 24 * time.Hour

// copyMedianStampKind is the fetch-state key that gates the
// pass's cadence: kept rows carry their own old stamps, so the
// newest row's stamp no longer says when the pass last ran.
const copyMedianStampKind = "blueprint_copy_medians"

// copyMedianMinSample is the thinnest corpus slice a stored
// copy median may stand on -- the abyssal corpus's bucket
// minimum, kept here too: below it a median is an anecdote,
// and the copy stays unpriced instead.
const copyMedianMinSample = 5

// copyMedianKey keys the stored copy medians: a blueprint
// type and a copy's remaining runs. The medians stratify by
// runs alone: the corpus's copy listings are overwhelmingly
// one efficiency grade, so per-efficiency strata would stand
// on samples too thin to name a price.
type copyMedianKey struct {
	typeID int64
	runs   int64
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
// user-selected basis: the hub region's stored typicals speak
// in the chosen mode, and the percent modifier is applied on
// top of every priced line. A hub with no stored typical for
// a type never borrows another hub's: the line falls through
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
	for _, ln := range lines {
		if !seen[ln.TypeID] {
			seen[ln.TypeID] = true
			typeIDs = append(typeIDs, ln.TypeID)
		}
	}
	itemPrices, err := app.GetItemPrices(ctx, regionID, typeIDs)
	if err != nil {
		return out, fmt.Errorf("appraisal: %w", err)
	}

	// Load order-book slices when walking is needed (CostToBuy, Buy/Split
	// mode, or Appraisal slippage check when a line's qty exceeds nearby depth).
	var sellBooks, buyBooks map[int64]pricingBookSlice
	needSellBooks := basis.CostToBuy
	if !needSellBooks && (mode == module.AppraisalModeMark || mode == module.AppraisalModeSell) {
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

	// Stored copy medians for the blueprint copy lines: a
	// copy prices from its type-and-runs median or not at
	// all, so the rows are read once for the copy lines'
	// distinct types and keyed by (type, runs). A copy row
	// can never carry runs 0, so a line with unknown runs
	// simply keys no median and stays unpriced.
	copyMedians := map[copyMedianKey]*db.BlueprintCopyMedian{}
	// The same rows per type, for a copy whose run count has
	// no median of its own (AppraisalTierCopyRunsEstimate).
	copyRuns := map[int64][]module.CopyRun{}
	{
		copyTypes := make([]int64, 0, len(lines))
		seenCopy := make(map[int64]bool, len(lines))
		for _, ln := range lines {
			if ln.BlueprintCopy && !seenCopy[ln.TypeID] {
				seenCopy[ln.TypeID] = true
				copyTypes = append(copyTypes, ln.TypeID)
			}
		}
		if len(copyTypes) > 0 {
			cmRows, err := app.queries.ListBlueprintCopyMediansForTypes(ctx, copyTypes)
			if err != nil {
				return out, fmt.Errorf("appraisal: copy medians: %w", err)
			}
			for i := range cmRows {
				copyMedians[copyMedianKey{cmRows[i].TypeID, cmRows[i].Runs}] = &cmRows[i]
				copyRuns[cmRows[i].TypeID] = append(copyRuns[cmRows[i].TypeID], module.CopyRun{
					Runs: cmRows[i].Runs, Price: cmRows[i].MedianPrice, AsOf: cmRows[i].ComputedAt,
				})
			}
		}
	}

	// Stored research medians for the researched originals: a
	// researched blueprint prices from its exact (type, ME, TE)
	// median, ahead of the market's unresearched figure.
	type researchKey struct{ typeID, me, te int64 }
	research := map[researchKey]db.BlueprintResearchMedian{}
	{
		var ids []int64
		seenRes := map[int64]bool{}
		for _, ln := range lines {
			if !ln.BlueprintCopy && (ln.MaterialEfficiency > 0 || ln.TimeEfficiency > 0) && !seenRes[ln.TypeID] {
				seenRes[ln.TypeID] = true
				ids = append(ids, ln.TypeID)
			}
		}
		if len(ids) > 0 {
			rows, err := app.queries.ListBlueprintResearchMediansForTypes(ctx, ids)
			if err != nil {
				return out, fmt.Errorf("appraisal: research medians: %w", err)
			}
			for _, r := range rows {
				research[researchKey{r.TypeID, r.Me, r.Te}] = r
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
		researched := !ln.BlueprintCopy && (ln.MaterialEfficiency > 0 || ln.TimeEfficiency > 0)
		rm, hasResearch := research[researchKey{ln.TypeID, ln.MaterialEfficiency, ln.TimeEfficiency}]
		if researched && hasResearch {
			al.UnitPrice = rm.MedianPrice
			al.LineValue = al.UnitPrice * float64(ln.Quantity)
			al.Tier = module.AppraisalTierResearchMedian
			al.AsOf = rm.ComputedAt
			al.Priced = true
			al.SampleCount = rm.SampleCount
			al.SellPrice = rm.MedianPrice
			al.MarkPrice = rm.MedianPrice
			al.Source = pricing.SourceContractHistory
			al.Confidence = pricing.ConfidenceFallback
		} else if ln.BlueprintCopy {
			if cm, ok := copyMedians[copyMedianKey{ln.TypeID, ln.Runs}]; ok {
				al.UnitPrice = cm.MedianPrice
				al.LineValue = al.UnitPrice * float64(ln.Quantity)
				al.Tier = module.AppraisalTierCopyMedian
				al.AsOf = cm.ComputedAt
				al.Priced = true
				al.SampleCount = cm.SampleCount
				al.SellPrice = cm.MedianPrice
				al.MarkPrice = cm.MedianPrice
				al.Source = pricing.SourceContractHistory
				al.Confidence = pricing.ConfidenceFallback
			} else if price, asOf, lo, hi, ok := module.CopyRunsEstimate(copyRuns[ln.TypeID], ln.Runs); ok {
				al.UnitPrice = price
				al.LineValue = al.UnitPrice * float64(ln.Quantity)
				al.Tier = module.AppraisalTierCopyRunsEstimate
				al.AsOf = asOf
				al.Priced = true
				al.SellPrice = price
				al.MarkPrice = price
				al.Source = pricing.SourceContractHistory
				al.Confidence = pricing.ConfidenceFallback
				al.DepthNote = module.CopyRunsEstimateNote(lo, hi)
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
		} else if ip, hasIP := itemPrices[ln.TypeID]; hasIP || len(sellBooks[ln.TypeID].orders) > 0 || len(buyBooks[ln.TypeID].orders) > 0 {
			if hasIP {
				al.BuyPrice = ip.Buy
				al.SellPrice = ip.Sell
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
			case basis.CostToBuy:
				sl := sellBooks[ln.TypeID]
				w, total := pricing.WalkBookWithFallback(sl.orders, "sell", qty, ip.Sell)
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
				} else if hasIP && (ip.Sell > 0 || ip.Mark > 0) {
					u := ip.Sell
					if u <= 0 {
						u = ip.Mark
					}
					al.UnitPrice = u
					al.LineValue = u * float64(ln.Quantity)
					al.Tier = pricingTierForItemPrice(ip, module.AppraisalModeSell)
					al.AsOf = ip.UpdatedAt
					al.Priced = true
					al.DepthNote = "Nothing on sale in this region"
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
				} else if hasIP && ip.Buy > 0 {
					al.UnitPrice = ip.Buy
					al.LineValue = ip.Buy * float64(ln.Quantity)
					al.Tier = pricingTierForItemPrice(ip, module.AppraisalModeBuy)
					al.AsOf = ip.UpdatedAt
					al.Priced = true
					al.DepthNote = "No open buy orders in this region"
				}
			case mode == module.AppraisalModeSplit:
				sellU := ip.Sell
				if sellU <= 0 {
					sellU = ip.Mark
				}
				buyU := ip.Buy
				sl := buyBooks[ln.TypeID]
				if w := pricing.WalkBook(sl.orders, "buy", qty, buyTarget(sl.sourceRegionID)); w.FilledQty > 0 {
					buyU = w.AvgUnitPrice
					al.SlippagePct = w.SlippagePct
					al.DepthNote = formatWalkNote(w, sl, true)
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
			case mode == module.AppraisalModeSell:
				u := ip.Sell
				if u <= 0 {
					u = ip.Mark
				}
				if u > 0 {
					al.UnitPrice = u
					al.LineValue = u * float64(ln.Quantity)
					al.Tier = pricingTierForItemPrice(ip, module.AppraisalModeSell)
					al.AsOf = ip.UpdatedAt
					al.Priced = true
					if sl := sellBooks[ln.TypeID]; len(sl.orders) > 0 && qty > pricing.TargetFillDepth(ip.DailyVolume14d) {
						w := pricing.WalkBook(sl.orders, "sell", qty)
						al.SlippagePct = w.SlippagePct
						al.DepthNote = formatWalkNote(w, sl, false)
					}
				}
			default: // AppraisalModeMark
				u := ip.Mark
				if u <= 0 {
					u = ip.Sell
				}
				if u <= 0 {
					u = ip.Buy
				}
				if u > 0 {
					al.UnitPrice = u
					al.LineValue = u * float64(ln.Quantity)
					al.Tier = pricingTierForItemPrice(ip, module.AppraisalModeMark)
					al.AsOf = ip.UpdatedAt
					al.Priced = true
					if sl := sellBooks[ln.TypeID]; len(sl.orders) > 0 && qty > pricing.TargetFillDepth(ip.DailyVolume14d) {
						w := pricing.WalkBook(sl.orders, "sell", qty)
						al.SlippagePct = w.SlippagePct
						al.DepthNote = formatWalkNote(w, sl, false)
					}
				}
			}
		}
		if al.Priced && al.Tier == module.AppraisalTierEstimate {
			if !tvLoaded {
				tvMap = app.storedTrueValues(ctx)
				tvLoaded = true
			}
			if tv, ok := tvMap[al.TypeID]; ok && tv.SellSamples >= 2 {
				al.SampleCount = tv.SellSamples
				al.EstimateBasis = trueValueBasis(tv)
			}
		}
		if researched && al.Tier != module.AppraisalTierResearchMedian {
			al.ResearchUnmatched = true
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
// sequence ("typical:4,fallback:1"), empty when nothing
// priced. The detail page words it for readers.
func appraisalTierMix(lines []module.AppraisedLine) string {
	counts := map[string]int{}
	for _, ln := range lines {
		if ln.Priced {
			counts[ln.Tier]++
		}
	}
	var parts []string
	for _, tier := range []string{module.AppraisalTierWorth, module.AppraisalTierBestSell, module.AppraisalTierTypical, module.AppraisalTierTypicalBuy, module.AppraisalTierTypicalSplit, module.AppraisalTierTypicalSplitSell, module.AppraisalTierTypicalSplitBuy, module.AppraisalTierBuyDepth, module.AppraisalTierSellDepth, module.AppraisalTierEstimate, module.AppraisalTierAbyssal, module.AppraisalTierCopyMedian, module.AppraisalTierCopyRunsEstimate, module.AppraisalTierResearchMedian, module.AppraisalTierOwnSplit, module.AppraisalTierFallback, module.AppraisalTierOwnFallbackSplit} {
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
	for i, it := range items {
		al := res.Lines[i]
		params := db.UpdatePublicContractItemAppraisalParams{
			RecordID: it.RecordID, PriceTier: al.Tier,
		}
		if al.Priced {
			params.UnitPrice = sql.NullFloat64{Float64: al.UnitPrice, Valid: true}
			params.LineValue = sql.NullFloat64{Float64: al.LineValue, Valid: true}
			params.PriceAsof = sql.NullTime{Time: al.AsOf, Valid: true}
		}
		if err := q.UpdatePublicContractItemAppraisal(ctx, params); err != nil {
			return fmt.Errorf("store line %d: %w", it.RecordID, err)
		}
	}
	// Deal score compares the ask against Mark (res); buyFloor records
	// the instant-flip floor beside it.
	ratio, hasRatio := appraisalDealRatio(contract, res)
	params := db.UpdatePublicContractAppraisalParams{
		ContractID: contractID, OfferedValue: res.OfferedValue, WantValue: res.WantValue,
		OfferedCost: cost.OfferedValue, WantCost: cost.WantValue,
		OfferedBuy: buyFloor.OfferedValue, WantBuy: buyFloor.WantValue,
		PricedLines: int64(res.PricedOffered), TotalLines: int64(res.OfferedLines),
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

// refreshBlueprintCopyMedians is the worker pass behind the
// copy-median tier (schema 061): it recomputes the stored
// medians from the live corpus at most once per
// copyMedianRefreshAge. Returns the number of (type, runs)
// rows stored, and 0 when the stored rows are still fresh.
func (app *Application) refreshBlueprintCopyMedians(ctx context.Context) int {
	st, err := app.queries.GetMarketFetchState(ctx, copyMedianStampKind)
	switch {
	case err == nil:
		if time.Since(st.AttemptedAt) < copyMedianRefreshAge {
			return 0
		}
	case !errors.Is(err, pgx.ErrNoRows):
		logging.Errorf("worker: copy medians: stamp: %v", err)
		return 0
	}
	now := time.Now().UTC()
	n, err := app.recomputeBlueprintCopyMedians(ctx, now)
	if err != nil {
		logging.Errorf("worker: copy medians: %v", err)
		return 0
	}
	app.recordMarketFetchAt(ctx, copyMedianStampKind, fetchStateOK, "", now)
	return n
}

// recomputeBlueprintCopyMedians distills the corpus (live
// asks plus asks that left before expiry) into the stored
// medians in one transaction. A fresh group replaces its row,
// a group under the minimum keeps its last row and stamp, and
// rows with no sample for copyMedianKeepFor are deleted:
// single-line item exchanges whose one stored line is an
// included copy with known runs, asked above zero, grouped
// by type and runs, at or over the minimum sample (the
// candidate query carries the shape and the gate). A
// contract's own ask is one listing among its group's; at
// the minimum sample the median stands on the group, not on
// any one listing, so no anti-anchoring machinery rides
// along. The corpus holds only live contracts (a row leaves
// when its contract does), so a group that falls under the
// sample simply stops being stored, and its copies fall back
// to honestly unpriced on the next reprice.
func (app *Application) recomputeBlueprintCopyMedians(ctx context.Context, now time.Time) (int, error) {
	cands, err := app.queries.ListBlueprintCopyMedianCandidates(ctx, copyMedianMinSample)
	if err != nil {
		return 0, fmt.Errorf("candidates: %w", err)
	}
	tx, err := app.pool.Begin(ctx)
	if err != nil {
		return 0, fmt.Errorf("begin copy median store: %w", err)
	}
	defer tx.Rollback(ctx)
	q := db.New(tx)
	if err := q.PruneBlueprintCopyMedians(ctx, now.Add(-copyMedianKeepFor)); err != nil {
		return 0, fmt.Errorf("prune stored medians: %w", err)
	}
	stored := 0
	for _, c := range cands {
		if !c.Runs.Valid {
			continue // the candidate query filters runs in; belt and braces
		}
		if err := q.InsertBlueprintCopyMedian(ctx, db.InsertBlueprintCopyMedianParams{
			TypeID: c.TypeID, Runs: c.Runs.Int64, MedianPrice: c.MedianPrice,
			SampleCount: c.SampleCount, ComputedAt: now,
		}); err != nil {
			return 0, fmt.Errorf("store median %d/%d: %w", c.TypeID, c.Runs.Int64, err)
		}
		stored++
	}
	// Researched originals (schema 108), from the same corpus at the
	// same minimum sample, replaced in the same transaction.
	research, err := q.ListBlueprintResearchMedianCandidates(ctx, copyMedianMinSample)
	if err != nil {
		return 0, fmt.Errorf("research candidates: %w", err)
	}
	if err := q.PruneBlueprintResearchMedians(ctx, now.Add(-copyMedianKeepFor)); err != nil {
		return 0, fmt.Errorf("prune research medians: %w", err)
	}
	for _, c := range research {
		if !c.Me.Valid || !c.Te.Valid {
			continue
		}
		if err := q.InsertBlueprintResearchMedian(ctx, db.InsertBlueprintResearchMedianParams{
			TypeID: c.TypeID, Me: c.Me.Int64, Te: c.Te.Int64, MedianPrice: c.MedianPrice,
			SampleCount: c.SampleCount, ComputedAt: now,
		}); err != nil {
			return 0, fmt.Errorf("store research median %d/%d/%d: %w", c.TypeID, c.Me.Int64, c.Te.Int64, err)
		}
		stored++
	}
	if err := tx.Commit(ctx); err != nil {
		return 0, fmt.Errorf("commit copy medians: %w", err)
	}
	return stored, nil
}
