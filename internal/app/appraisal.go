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
// Every line prices in the house order (sell mode), from stored
// data only:
//  1. our own worth (the 7-day traded average kept inside the
//     best buy and best sell), while the row is fresh;
//  2. the stored true-value estimated sell;
//  3. our own best sell, while the row is fresh;
//  4. the Fuzzwork fallback's five-percent sell, inside its hard
//     expiry, provenance and as-of attached;
//  5. our own worth or best sell again however old (the floor
//     rule: a stale own row still speaks, with its age, when the
//     fallback is expired or absent);
//  6. the stored build cost, then unpriced -- an honest gap.
//     CCP's guide average is banned as a price source and is
//     never consulted here.
//
// Buy mode walks the buy orders for each line's quantity (an
// instant sale), split averages the sell order with that walk,
// and CostToBuy walks the sell orders instead (what the units
// cost now); see depthWalk.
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
// tier "copy_median", or it is unpriced. An original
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

// copyMedianMinSample is the thinnest corpus slice a stored
// copy median may stand on -- the abyssal corpus's bucket
// minimum, kept here too: below it a median is an anecdote,
// and the copy stays unpriced instead.
const copyMedianMinSample = 5

// appraisalPrice is one type's resolved unit price: the
// figure, the tier that spoke, and when that tier's figure was
// current. ok is false when no tier could speak.
type appraisalPrice struct {
	unit float64
	tier string
	asOf time.Time
	ok   bool
}

// copyMedianKey keys the stored copy medians: a blueprint
// type and a copy's remaining runs. The medians stratify by
// runs alone -- the corpus's copy listings are overwhelmingly
// one efficiency grade, so per-efficiency strata would stand
// on samples too thin to name a price.
type copyMedianKey struct {
	typeID int64
	runs   int64
}

// resolveAppraisalPrice applies the house order to one type's
// three stored rows (any may be nil). Pure, so the order and
// the floor rule are testable without a database.
func resolveAppraisalPrice(own *db.MarketRegionStat, tv *db.TrueValue, fb *db.MarketStatsFallback, now time.Time) appraisalPrice {
	return resolveAppraisalPriceMode(own, tv, fb, now, module.AppraisalModeSell)
}

// typicalForMode reads one swept region row in a pricing
// mode: its sell side, its buy side, or split between them.
// A split with only one side uses that side and says so in
// its tier. ok is false when the row has no usable side.
func typicalForMode(own *db.MarketRegionStat, mode string) (appraisalPrice, bool) {
	if own == nil {
		return appraisalPrice{}, false
	}
	switch mode {
	case module.AppraisalModeBuy:
		// A buy side with no bid near its anchor (buy_far, schema 204)
		// has no typical to price at.
		if own.TypicalBuy > 0 && own.BuyFar&farNoneInBand == 0 {
			return appraisalPrice{unit: own.TypicalBuy, tier: module.AppraisalTierTypicalBuy, asOf: own.UpdatedAt, ok: true}, true
		}
	case module.AppraisalModeSplit:
		switch {
		case own.TypicalSell > 0 && own.TypicalBuy > 0:
			return appraisalPrice{unit: (own.TypicalSell + own.TypicalBuy) / 2, tier: module.AppraisalTierTypicalSplit, asOf: own.UpdatedAt, ok: true}, true
		case own.TypicalSell > 0:
			return appraisalPrice{unit: own.TypicalSell, tier: module.AppraisalTierTypicalSplitSell, asOf: own.UpdatedAt, ok: true}, true
		case own.TypicalBuy > 0:
			return appraisalPrice{unit: own.TypicalBuy, tier: module.AppraisalTierTypicalSplitBuy, asOf: own.UpdatedAt, ok: true}, true
		}
	default: // sell
		if own.TypicalSell > 0 {
			return appraisalPrice{unit: own.TypicalSell, tier: module.AppraisalTierTypical, asOf: own.UpdatedAt, ok: true}, true
		}
	}
	return appraisalPrice{}, false
}

// resolveAppraisalPriceMode is resolveAppraisalPrice in a pricing
// mode. Sell keeps the sell order, buy reads only buy-side figures,
// and split averages the two when both price.
func resolveAppraisalPriceMode(own *db.MarketRegionStat, tv *db.TrueValue, fb *db.MarketStatsFallback, now time.Time, mode string) appraisalPrice {
	switch mode {
	case module.AppraisalModeBuy:
		return resolveAppraisalBuy(own, fb, now)
	case module.AppraisalModeSplit:
		return splitAppraisalPrice(resolveAppraisalSell(own, tv, fb, now), resolveAppraisalBuy(own, fb, now))
	}
	return resolveAppraisalSell(own, tv, fb, now)
}

// resolveAppraisalSell is the sell-side order: fresh typical sell, the
// stored estimate, the fallback's median sell, the stale typical sell
// with its age, then build cost.
func resolveAppraisalSell(own *db.MarketRegionStat, tv *db.TrueValue, fb *db.MarketStatsFallback, now time.Time) appraisalPrice {
	fresh := own != nil && now.Sub(ownVerifiedAt(own)) < fallbackOwnFresh
	if p, ok := worthPrice(own); ok && fresh {
		return p
	}
	if tv != nil {
		if est, ok := storedEstimate(*tv); ok {
			return appraisalPrice{unit: est, tier: module.AppraisalTierEstimate, asOf: tv.ComputedAt, ok: true}
		}
	}
	if p, ok := bestSellPrice(own); ok && fresh {
		return p
	}
	if fb != nil && fb.FivepctSell > 0 && now.Sub(fb.SourceAsof) < fallbackHardExpiry {
		return appraisalPrice{unit: fb.FivepctSell, tier: module.AppraisalTierFallback, asOf: fb.SourceAsof, ok: true}
	}
	// The floor rule: our own row, however old, still speaks when
	// the fallback cannot -- and its as-of travels with it, so no
	// reader mistakes it for fresh.
	if p, ok := worthPrice(own); ok {
		return p
	}
	if p, ok := bestSellPrice(own); ok {
		return p
	}
	if tv != nil && tv.BuildCost > 0 {
		return appraisalPrice{unit: tv.BuildCost, tier: module.AppraisalTierBuildCost, asOf: tv.ComputedAt, ok: true}
	}
	return appraisalPrice{tier: module.AppraisalTierUnpriced}
}

// worthPrice is a row's worth (schema 201): the 7-day traded average
// kept inside the best buy and best sell, as of the row's sweep.
func worthPrice(own *db.MarketRegionStat) (appraisalPrice, bool) {
	if own == nil || !own.Worth.Valid || own.Worth.Float64 <= 0 {
		return appraisalPrice{}, false
	}
	return appraisalPrice{unit: own.Worth.Float64, tier: module.AppraisalTierWorth, asOf: ownVerifiedAt(own), ok: true}, true
}

// bestSellPrice is a row's best sell, as of the row's sweep. A best
// sell outside its side's typical band (sell_far, schema 204) is no
// price: the order falls to the next tier.
func bestSellPrice(own *db.MarketRegionStat) (appraisalPrice, bool) {
	if own == nil || own.BestSell <= 0 || own.SellFar&farBestOutside != 0 {
		return appraisalPrice{}, false
	}
	return appraisalPrice{unit: own.BestSell, tier: module.AppraisalTierBestSell, asOf: ownVerifiedAt(own), ok: true}, true
}

// resolveAppraisalBuy is the buy-side order: fresh typical buy, the
// fallback's median buy, the stale typical buy with its age, then
// unpriced. The sell estimate and build cost never stand in: neither
// is what an instant sale returns.
func resolveAppraisalBuy(own *db.MarketRegionStat, fb *db.MarketStatsFallback, now time.Time) appraisalPrice {
	if p, ok := typicalForMode(own, module.AppraisalModeBuy); ok && now.Sub(ownVerifiedAt(own)) < fallbackOwnFresh {
		return p
	}
	if fb != nil && fb.MedianBuy > 0 && now.Sub(fb.SourceAsof) < fallbackHardExpiry {
		return appraisalPrice{unit: fb.MedianBuy, tier: module.AppraisalTierFallback, asOf: fb.SourceAsof, ok: true}
	}
	if p, ok := typicalForMode(own, module.AppraisalModeBuy); ok {
		return p
	}
	return appraisalPrice{tier: module.AppraisalTierUnpriced}
}

// splitAppraisalPrice averages the sell and buy results when both
// price, with the older as-of: two typicals stay the typical split,
// any other pair is our own price, named with Fuzzwork when it is one
// half. Otherwise the side that priced speaks alone.
func splitAppraisalPrice(sell, buy appraisalPrice) appraisalPrice {
	switch {
	case sell.ok && buy.ok:
		p := appraisalPrice{unit: (sell.unit + buy.unit) / 2, asOf: sell.asOf, ok: true}
		if buy.asOf.Before(p.asOf) {
			p.asOf = buy.asOf
		}
		switch {
		case sell.tier == module.AppraisalTierTypical && module.IsTypicalTier(buy.tier):
			p.tier = module.AppraisalTierTypicalSplit
		case sell.tier == module.AppraisalTierBuildCost:
			// Keeps the build cost's asterisk wherever it is shown.
			p.tier = module.AppraisalTierBuildCost
		case sell.tier == module.AppraisalTierFallback || buy.tier == module.AppraisalTierFallback:
			p.tier = module.AppraisalTierOwnFallbackSplit
		default:
			p.tier = module.AppraisalTierOwnSplit
		}
		return p
	case sell.ok:
		if sell.tier == module.AppraisalTierTypical {
			sell.tier = module.AppraisalTierTypicalSplitSell
		}
		return sell
	case buy.ok:
		if buy.tier == module.AppraisalTierTypicalBuy {
			buy.tier = module.AppraisalTierTypicalSplitBuy
		}
		return buy
	}
	return appraisalPrice{tier: module.AppraisalTierUnpriced}
}

// AppraiseLines prices a line list from stored data only: the
// three pricing tables are read once per distinct type set,
// and each line resolves through the house order. It is the
// module.Deps seam the contracts module (and, later, the
// appraisal tool) consumes; the worker's contract pass calls
// it too.
func (app *Application) AppraiseLines(ctx context.Context, lines []module.AppraisalLine) (module.Appraisal, error) {
	return app.AppraiseLinesWithBasis(ctx, lines, module.AppraisalBasis{})
}

// depthOrder is one open order on one side of a book, for walking
// a quantity through it.
type depthOrder struct {
	price  float64
	volume int64
}

// depthBook is one side of one type's book, best order first: the
// highest buy first on the buy side, the lowest sell first on the
// sell side.
type depthBook struct {
	orders         []depthOrder
	asOf           time.Time
	sourceRegionID int64
	storedCap      bool
}

// bookDepthOrders turns one side of a held book into walk order. A
// held side is sorted by price ascending, so sells are already
// cheapest first and buys are reversed to put the highest first.
func bookDepthOrders(side []bookOrder, buy bool) []depthOrder {
	orders := make([]depthOrder, len(side))
	for i := range side {
		o := side[i]
		if buy {
			o = side[len(side)-1-i]
		}
		orders[i] = depthOrder{price: o.Price, volume: o.VolumeRemain}
	}
	return orders
}

// walkDepth fills up to qty units against orders given best first:
// selling into the buy side (what an instant sale gets) or buying
// from the sell side (what the units cost now). Returns the total
// ISK value of the filled units, the units filled (0..qty), and the
// number of orders used.
func walkDepth(orders []depthOrder, qty int64) (filledValue float64, filledQty int64, ordersUsed int) {
	if qty <= 0 {
		return 0, 0, 0
	}
	rem := qty
	for _, o := range orders {
		if rem <= 0 {
			break
		}
		if o.price <= 0 || o.volume <= 0 {
			continue
		}
		take := min(rem, o.volume)
		filledValue += float64(take) * o.price
		filledQty += take
		ordersUsed++
		rem -= take
	}
	return filledValue, filledQty, ordersUsed
}

// depthWalk walks qty units through one side of a book: the buy side
// for an instant sale, the sell side for the cost to buy now. On the
// buy side p.unit is the average price of the filled units; on the
// sell side it is the cost of all qty units over qty, with any units
// past the book priced at the highest sell walked (the planner's
// walkSellCents uses the same rule). p.ok is false when nothing
// filled, and note says how the fill went in the words the appraisal
// shows beside the line.
func depthWalk(bk depthBook, qty int64, buy bool) (p appraisalPrice, filled int64, note string) {
	val, filled, used := walkDepth(bk.orders, qty)
	if filled == 0 {
		return appraisalPrice{}, 0, ""
	}
	tier, word := module.AppraisalTierSellDepth, "sell order"
	if buy {
		tier, word = module.AppraisalTierBuyDepth, "buy order"
	}
	if used != 1 {
		word += "s"
	}
	p = appraisalPrice{unit: val / float64(filled), tier: tier, asOf: bk.asOf, ok: true}
	if filled == qty {
		return p, filled, fmt.Sprintf("Filled across %d %s", used, word)
	}
	across := fmt.Sprintf("%d %s", used, word)
	if bk.storedCap && len(bk.orders) >= storedBookDepth {
		across = fmt.Sprintf("top %d stored %s", used, word)
	}
	avgFilled := p.unit
	rest := "unfilled"
	if !buy {
		// Every order was used, so the last valid one is the highest.
		var highest float64
		for _, o := range bk.orders {
			if o.price > 0 && o.volume > 0 {
				highest = o.price
			}
		}
		p.unit = (val + float64(qty-filled)*highest) / float64(qty)
		rest = "more priced at the highest sell, " + esi.FormatISK(highest) + " ISK"
	}
	return p, filled, fmt.Sprintf("Partial fill: %s of %s units filled across %s (%s ISK avg on filled); %s %s",
		esi.FormatInt(filled), esi.FormatInt(qty), across, esi.FormatISK(avgFilled), esi.FormatInt(qty-filled), rest)
}

// loadBuyDepthBooks reads the buy side of typeIDs' books in
// regionID, highest first, without bait bids: a bid over five times
// the side's typical anchor (typicalAnchor, read per book's source
// region; the bids' own half nearest the spread when the rows give
// none) is left out of the walk. See loadDepthBooks.
func (app *Application) loadBuyDepthBooks(ctx context.Context, regionID int64, typeIDs []int64) (map[int64]depthBook, error) {
	books, err := app.loadDepthBooks(ctx, regionID, typeIDs, true)
	if err != nil || len(books) == 0 {
		return books, err
	}
	byRegion := make(map[int64][]int64)
	ids := make([]int64, 0, len(books))
	for id, bk := range books {
		byRegion[bk.sourceRegionID] = append(byRegion[bk.sourceRegionID], id)
		ids = append(ids, id)
	}
	universe, err := app.anchorFiguresFor(ctx, marketUniverseRegion, ids)
	if err != nil {
		return nil, fmt.Errorf("buy anchors: %w", err)
	}
	for region, regionIDs := range byRegion {
		own, err := app.anchorFiguresFor(ctx, region, regionIDs)
		if err != nil {
			return nil, fmt.Errorf("buy anchors: %w", err)
		}
		for _, id := range regionIDs {
			anchor, _ := typicalAnchor(region, own[id], universe[id], true)
			bk := books[id]
			bk.orders = withoutBaitBids(bk.orders, anchor)
			books[id] = bk
		}
	}
	return books, nil
}

// withoutBaitBids drops the bids over five times the anchor from a buy
// side read best first; with no anchor, trimSorted's own (the half of
// the side nearest the spread) is the one.
func withoutBaitBids(orders []depthOrder, anchor float64) []depthOrder {
	if len(orders) == 0 {
		return orders
	}
	limit := trimSorted(len(orders), func(i int) float64 { return orders[i].price }, anchor).Anchor * typicalBandFactor
	kept := make([]depthOrder, 0, len(orders))
	for _, o := range orders {
		if o.price <= limit {
			kept = append(kept, o)
		}
	}
	return kept
}

// loadSellDepthBooks reads the sell side of typeIDs' books in
// regionID, lowest first; see loadDepthBooks.
func (app *Application) loadSellDepthBooks(ctx context.Context, regionID int64, typeIDs []int64) (map[int64]depthBook, error) {
	return app.loadDepthBooks(ctx, regionID, typeIDs, false)
}

// SellOrderDepth implements module.Deps: the sell side of typeIDs'
// books in regionID, lowest price first (see loadDepthBooks).
func (app *Application) SellOrderDepth(ctx context.Context, regionID int64, typeIDs []int64) (map[int64][]module.BookLevel, error) {
	books, err := app.loadSellDepthBooks(ctx, regionID, typeIDs)
	if err != nil {
		return nil, err
	}
	out := make(map[int64][]module.BookLevel, len(books))
	for id, bk := range books {
		levels := make([]module.BookLevel, 0, len(bk.orders))
		for _, o := range bk.orders {
			if o.price > 0 && o.volume > 0 {
				levels = append(levels, module.BookLevel{Price: o.price, Volume: o.volume})
			}
		}
		if len(levels) > 0 {
			out[id] = levels
		}
	}
	return out, nil
}

// loadDepthBooks reads one side of typeIDs' books in regionID, best
// order first, preferring the full in-memory swept book at any age
// (asOf is its sweep time) and falling back to the top stored
// orders in market_book_orders (storedCap set, so a walk that runs
// out can say it saw only the stored depth). Global-market types
// (PLEX) absent from regionID read from the global market book
// under the same rule.
func (app *Application) loadDepthBooks(ctx context.Context, regionID int64, typeIDs []int64, buy bool) (map[int64]depthBook, error) {
	out := make(map[int64]depthBook, len(typeIDs))
	if len(typeIDs) == 0 {
		return out, nil
	}
	isBuy := int64(0)
	if buy {
		isBuy = 1
	}
	loadRegion := func(regID int64, ids []int64) error {
		if hb := app.heldHubBook(regID); hb != nil {
			for _, id := range ids {
				tb := hb.types[id]
				if tb == nil {
					continue
				}
				side := tb.sells
				if buy {
					side = tb.buys
				}
				if len(side) == 0 {
					continue
				}
				out[id] = depthBook{
					orders:         bookDepthOrders(side, buy),
					asOf:           hb.sweptAt,
					sourceRegionID: regID,
				}
			}
			return nil
		}
		rows, err := app.queries.ListMarketBookSideOrdersForTypes(ctx, db.ListMarketBookSideOrdersForTypesParams{
			RegionID:   regID,
			TypeIds:    ids,
			IsBuyOrder: isBuy,
		})
		if err != nil {
			return err
		}
		for _, r := range rows {
			bk := out[r.TypeID]
			bk.orders = append(bk.orders, depthOrder{price: r.Price, volume: r.VolumeRemain})
			if r.UpdatedAt.After(bk.asOf) {
				bk.asOf = r.UpdatedAt
			}
			bk.sourceRegionID = regID
			bk.storedCap = true
			out[r.TypeID] = bk
		}
		return nil
	}
	if err := loadRegion(regionID, typeIDs); err != nil {
		return nil, fmt.Errorf("book depth: %w", err)
	}
	if globalMarketRegion != 0 && globalMarketRegion != regionID {
		var missing []int64
		for _, id := range typeIDs {
			if _, ok := out[id]; !ok {
				missing = append(missing, id)
			}
		}
		if len(missing) > 0 {
			if err := loadRegion(globalMarketRegion, missing); err != nil {
				return nil, fmt.Errorf("global book depth: %w", err)
			}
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
	case module.AppraisalModeBuy, module.AppraisalModeSplit:
	default:
		mode = module.AppraisalModeSell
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
	// The stat pack loader reads the three pricing tables once
	// for the distinct types, global-market rows included (see
	// the basis doc above).
	packs, err := app.loadStatPacks(ctx, regionID, typeIDs)
	if err != nil {
		return out, fmt.Errorf("appraisal: %w", err)
	}
	own := make(map[int64]*db.MarketRegionStat, len(packs))
	tvs := make(map[int64]*db.TrueValue, len(packs))
	fbs := make(map[int64]*db.MarketStatsFallback, len(packs))
	for id, p := range packs {
		if p.Own != nil {
			own[id] = p.Own
		}
		if p.Estimate != nil {
			tvs[id] = p.Estimate
		}
		if p.Fallback != nil {
			fbs[id] = p.Fallback
		}
	}
	// The books a line walks for its quantity: the sell side for the
	// cost to buy now, the buy side for an instant sale (buy mode, and
	// the buy half of split).
	var books map[int64]depthBook
	switch {
	case basis.CostToBuy:
		books, err = app.loadSellDepthBooks(ctx, regionID, typeIDs)
	case mode == module.AppraisalModeBuy || mode == module.AppraisalModeSplit:
		books, err = app.loadBuyDepthBooks(ctx, regionID, typeIDs)
	}
	if err != nil {
		return out, fmt.Errorf("appraisal: %w", err)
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

	now := time.Now().UTC()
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
		} else if ln.BlueprintCopy {
			if cm, ok := copyMedians[copyMedianKey{ln.TypeID, ln.Runs}]; ok {
				al.UnitPrice = cm.MedianPrice
				al.LineValue = al.UnitPrice * float64(ln.Quantity)
				al.Tier = module.AppraisalTierCopyMedian
				al.AsOf = cm.ComputedAt
				al.Priced = true
				al.SampleCount = cm.SampleCount
			}
		} else if ab, ok := abyssalByItem[ln.ItemID]; ok && ln.ItemID > 0 {
			al.UnitPrice = ab.EstValue.Float64
			al.LineValue = al.UnitPrice * float64(ln.Quantity)
			al.Tier = module.AppraisalTierAbyssal
			al.AsOf = ab.ScoredAt.Time
			al.Priced = true
		} else {
			sell := func() appraisalPrice {
				return resolveAppraisalSell(own[ln.TypeID], tvs[ln.TypeID], fbs[ln.TypeID], now)
			}
			buy := func() appraisalPrice {
				return resolveAppraisalBuy(own[ln.TypeID], fbs[ln.TypeID], now)
			}
			bk := books[ln.TypeID]
			walked, filled, note := depthWalk(bk, max(ln.Quantity, 1), !basis.CostToBuy)
			var p appraisalPrice
			value := -1.0 // -1: the unit price times the quantity
			switch {
			case basis.CostToBuy && walked.ok:
				p = walked
			case basis.CostToBuy:
				p, note = sell(), "Nothing on sale in this region"
			case mode == module.AppraisalModeBuy && walked.ok:
				// An instant sale gets only what the buy orders
				// take: units past them stay unpriced.
				p = walked
				value = walked.unit * float64(min(filled, ln.Quantity))
				if ln.Quantity > 0 {
					p.unit = value / float64(ln.Quantity)
				}
			case mode == module.AppraisalModeBuy:
				p, note = buy(), "No open buy orders in this region"
			case mode == module.AppraisalModeSplit:
				b := buy()
				if walked.ok {
					b = walked
				} else {
					note = ""
				}
				p = splitAppraisalPrice(sell(), b)
			default:
				p = sell()
			}
			if p.ok {
				al.UnitPrice, al.LineValue = p.unit, p.unit*float64(ln.Quantity)
				if value >= 0 {
					al.LineValue = value
				}
				al.Tier, al.AsOf, al.Priced = p.tier, p.asOf, true
				switch {
				case (p.tier == module.AppraisalTierBuyDepth || p.tier == module.AppraisalTierSellDepth) && bk.sourceRegionID != 0 && bk.sourceRegionID != regionID:
					al.SourceRegionID = bk.sourceRegionID
				case module.IsTypicalTier(p.tier):
					if row := own[ln.TypeID]; row != nil && row.RegionID != regionID {
						// The price spoke from another region's book
						// (the global market's, per the fill above):
						// the line carries that provenance so no
						// reader words it as the basis hub's price.
						al.SourceRegionID = row.RegionID
					}
				}
			}
			al.DepthNote = note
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
	for _, tier := range []string{module.AppraisalTierWorth, module.AppraisalTierBestSell, module.AppraisalTierTypical, module.AppraisalTierTypicalBuy, module.AppraisalTierTypicalSplit, module.AppraisalTierTypicalSplitSell, module.AppraisalTierTypicalSplitBuy, module.AppraisalTierBuyDepth, module.AppraisalTierSellDepth, module.AppraisalTierEstimate, module.AppraisalTierAbyssal, module.AppraisalTierCopyMedian, module.AppraisalTierResearchMedian, module.AppraisalTierOwnSplit, module.AppraisalTierFallback, module.AppraisalTierOwnFallbackSplit} {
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
	// The deal is judged on what the items cost to buy now: each
	// line's quantity walks The Forge's sell orders, and items with
	// no market keep their estimates (abyssal, copy and research
	// medians price before any walk). res stays the worth-based value
	// the pages show.
	cost, err := app.AppraiseLinesWithBasis(ctx, lines, module.AppraisalBasis{
		RegionID: module.TheForgeRegionID, Mode: module.AppraisalModeSell, Percent: 100, CostToBuy: true,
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
	ratio, hasRatio := appraisalDealRatio(contract, cost)
	params := db.UpdatePublicContractAppraisalParams{
		ContractID: contractID, OfferedValue: res.OfferedValue, WantValue: res.WantValue,
		OfferedCost: cost.OfferedValue, WantCost: cost.WantValue,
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
	stamp, err := app.queries.GetBlueprintCopyMediansStamp(ctx)
	switch {
	case err == nil:
		if time.Since(stamp) < copyMedianRefreshAge {
			return 0
		}
	case !errors.Is(err, pgx.ErrNoRows):
		logging.Errorf("worker: copy medians: stamp: %v", err)
		return 0
	}
	n, err := app.recomputeBlueprintCopyMedians(ctx, time.Now().UTC())
	if err != nil {
		logging.Errorf("worker: copy medians: %v", err)
		return 0
	}
	return n
}

// recomputeBlueprintCopyMedians distills the live corpus
// into the stored medians in one replace-all transaction:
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
	if err := q.DeleteBlueprintCopyMedians(ctx); err != nil {
		return 0, fmt.Errorf("clear stored medians: %w", err)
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
	if err := q.DeleteBlueprintResearchMedians(ctx); err != nil {
		return 0, fmt.Errorf("clear research medians: %w", err)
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
