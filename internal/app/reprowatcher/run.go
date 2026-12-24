package reprowatcher

// run.go ranks one comparison from stored rows only — no ESI call at
// render. Source quotes come from the regional top book for selected
// regions and from the sweep's per-location bests for selected
// stations and public structures, the latter distilled from the full
// book so a place counts even when none of its orders made the
// region's top book. Output quotes use Jita 4-4 or The Forge's
// volume-weighted history; courier percent uses Jita buy. Break-even is a
// property of the item and the settings, and one row per item and
// source region differs only by what the raw item costs there.

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"sort"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"

	"evesynapse/internal/app/module"
	db "evesynapse/internal/db/sqlc"
	"evesynapse/internal/esi"
	"evesynapse/internal/itemsheet"
)

const (
	// jitaStation is Jita IV - Moon 4 - Caldari Navy Assembly Plant:
	// the fixed benchmark location, matched exactly — The Forge's
	// regional best is never its stand-in.
	jitaStation = int64(60003760)
	// jitaRegion is The Forge, the region whose sweep stamp keeps the
	// Jita 4-4 station rows fresh.
	// quoteChunk bounds one ANY() read's type list; the book reads
	// walk it in order so a whole-catalog run never hands the planner
	// a five-thousand-value array in one breath.
	quoteChunk = 500
	// rowCap bounds the rows one run returns: everything is ranked
	// before the cut, so the best deals always head the list. The
	// results are then paged a pageSize at a time.
	rowCap = 200
	// pageSize is the ranked rows one results page shows. Paging is
	// server-side: each pager button re-posts the whole settings form
	// with its own page number, so an unsaved ad-hoc run pages too.
	// A page flip re-runs, and stored books change any time — rows
	// may move between pages, which the player accepts.
	pageSize = 25
	// The stored-book age limits are the sweep workers' own policy:
	// a hub sweeps every 5 minutes, an outer region every 15, and a
	// stored book serves for two gates plus a margin.
	hubSweepGate    = 5 * time.Minute
	outerSweepGate  = 15 * time.Minute
	bookServeMargin = 5 * time.Minute
)

// resultRow is one ranked (item, region) comparison. Every figure is
// per one unit of the input item, pre-formatted.
type resultRow struct {
	TypeID                      int64
	RegionID                    int64
	Name                        string
	RegionName                  string
	Buy, Sell                   string
	Average                     string
	BuyPlace                    string
	SellPlace                   string
	Value                       string
	BreakEven                   string
	Profit                      string
	ProfitPct                   string
	ProfitGood                  bool
	OutputValue, BreakEvenValue float64
	// BuyGood/Bad and SellGood/Bad colour the raw price cells:
	// a source price under break-even is a profitable purchase,
	// over it a losing one; no quote or no break-even colours
	// nothing.
	BuyGood  bool
	BuyBad   bool
	SellGood bool
	SellBad  bool
	Flags    []string
	Tooltip  *valueTooltip
}

// runOutcome is one ranked run: the rows, what the run could not use
// and why, and whether the ranking had a benchmark to rank against.
type runOutcome struct {
	Rows       []resultRow
	Notes      []string
	Skipped    []string
	Truncated  bool
	Candidates int
	RunAt      string
	Ranked     bool // false when a requested live benchmark is stale

	// Total counts the ranked rows before the page was cut (the
	// truncation note quotes it); Page/Pages carry the pager's own
	// numbers, with PrevPage/NextPage for the template to avoid
	// arithmetic.
	Total              int
	Page, Pages        int
	PrevPage, NextPage int
}

// paginate cuts the ranked rows down to one page, clamping the wanted
// page into the pages the rows make. Books change any time a flip
// re-runs, so rows may land on a different page than before; that is
// the accepted cost of not freezing a snapshot.
func (o *runOutcome) paginate(page int) {
	o.Total = len(o.Rows)
	lo, hi, pages := module.PageWindow(page, o.Total, pageSize)
	o.Page = min(max(page, 1), pages)
	o.Pages = pages
	o.PrevPage, o.NextPage = o.Page-1, o.Page+1
	o.Rows = o.Rows[lo:hi]
}

type rawBests struct {
	sell, buy       float64
	average         float64
	sellLoc, buyLoc int64
}

type typeFigures struct {
	calc        calcResult
	historyDays int
	priced      bool // false when the Jita benchmark was unavailable
	effPct      float64
	effKind     string
	missing     []int64 // yielded materials with no Jita quote on the chosen side
	nonMarket   []int64 // of those, the ones CCP does not publish on the market
}

// bookKey identifies one item's quotes in one source region.
type bookKey struct{ region, typeID int64 }

func (p *page) run(ctx context.Context, s settings, cat *catalog) (*runOutcome, error) {
	out := &runOutcome{RunAt: time.Now().UTC().Format("Jan 2, 15:04 UTC")}
	regions := p.settingsRegions(ctx, s)
	groupSel := cat.closure(s.Groups)
	groupSet := make(map[int64]bool, len(groupSel))
	for _, id := range groupSel {
		groupSet[id] = true
	}
	queryGroups := slices.Clone(groupSel)
	for _, t := range toggles {
		if s.toggleOn(t.Key) { // legacy v1 profiles
			queryGroups = append(queryGroups, cat.closure([]int64{t.Fam})...)
		}
	}
	queryGroups = sortedUnique(queryGroups)
	if len(queryGroups) == 0 && len(s.Items) == 0 {
		out.Notes = append(out.Notes, "Pick something to compare: tick a market group, a quick family or individual items.")
		return out, nil
	}

	// Locations: revalidate each saved id; a station gone from the
	// SDE or a structure off CCP's public list narrows the search
	// with a note instead of silently widening it.
	locations, locNotes, err := p.resolveLocations(ctx, s.Locations)
	if err != nil {
		return nil, err
	}
	out.Notes = append(out.Notes, locNotes...)
	if len(regions) == 0 && len(locations) == 0 {
		out.Notes = append(out.Notes, "Pick at least one source region or one source place.")
		return out, nil
	}
	candidates, err := p.candidates(ctx, s, cat, queryGroups, groupSet)
	if err != nil {
		return nil, err
	}
	out.Candidates = len(candidates)
	if len(candidates) == 0 {
		out.Notes = append(out.Notes, "No reprocessable items match the selected groups and tiers.")
		return out, nil
	}
	typeIDs := make([]int64, 0, len(candidates))
	for _, c := range candidates {
		typeIDs = append(typeIDs, c.row.TypeID)
	}
	raws, err := p.rawBests(ctx, regions, locations, typeIDs, s.securities())
	if err != nil {
		return nil, err
	}

	// Freshness: every region that could carry a row — the chosen
	// ones, the ones the selected places live in, and The Forge
	// (whose sweep keeps the Jita 4-4 rows) — must hold a book within
	// the serve window. A stale region's rows are dropped and named,
	// never shown as if they were current.
	stampRegions := append(slices.Clone(regions), defaultRegion)
	for key := range raws {
		stampRegions = append(stampRegions, key.region)
	}
	stamps, err := p.queries.StatsRegionSweepsByRegions(ctx, sortedUnique(stampRegions))
	if err != nil {
		return nil, err
	}
	swept := map[int64]time.Time{}
	for _, st := range stamps {
		swept[st.RegionID] = st.SweptAt
	}
	freshRegion := func(id int64) bool {
		at, ok := swept[id]
		return ok && freshStamp(at, p.deps.MarketHubRegion(id))
	}
	stale := map[int64]bool{}
	for key := range raws {
		if !freshRegion(key.region) {
			delete(raws, key)
			stale[key.region] = true
		}
	}
	for _, id := range regions {
		if !freshRegion(id) {
			stale[id] = true
		}
	}
	for _, id := range sortedUniqueKeys(stale) {
		name, ok := p.deps.MarketRegionName(ctx, id)
		if !ok {
			name = fmt.Sprintf("Region #%d", id)
		}
		out.Skipped = append(out.Skipped, name)
	}
	forgeFresh := freshRegion(defaultRegion)
	outputDays := quoteDays(s.OutputSide)
	out.Ranked = forgeFresh || outputDays > 0
	if !out.Ranked {
		out.Notes = append(out.Notes,
			"The Jita 4-4 benchmark is stale or unswept: raw prices show, reprocessed values and profits do not.")
	} else if len(out.Skipped) > 0 {
		out.Notes = append(out.Notes,
			fmt.Sprintf("%s %s no recent book and %s skipped: %s.", plural(len(out.Skipped), "region"),
				pluralWord(len(out.Skipped), "has", "have"), pluralWord(len(out.Skipped), "was", "were"),
				strings.Join(out.Skipped, ", ")))
	}

	// Restrict the recipe and benchmark reads to surviving source types.
	averages, err := p.inputHistory(ctx, s, raws, out)
	if err != nil {
		return nil, err
	}
	active := make(map[int64]bool, len(typeIDs))
	for key, best := range raws {
		best.average = averages[key]
		active[key.typeID] = true
	}
	if len(active) == 0 {
		return out, nil
	}
	typeIDs = sortedUniqueKeys(active)
	outputs, err := p.outputMap(ctx, typeIDs)
	if err != nil {
		return nil, err
	}

	// Fetch each output quote once, irrespective of source region.
	materials := make([]int64, 0, 128)
	seenMat := map[int64]bool{}
	for _, outs := range outputs {
		for _, o := range outs {
			if !seenMat[o.materialID] {
				seenMat[o.materialID] = true
				materials = append(materials, o.materialID)
			}
		}
	}
	// Which yielded materials are market-traded at all: a recipe
	// output that CCP has unpublished has zero market value even
	// where stale order rows still read a price, per the plan's
	// missing-prices rule.
	market := map[int64]bool{}
	if out.Ranked {
		for _, chunk := range chunks(materials, quoteChunk) {
			rows, err := p.queries.ListReproWatcherMarketMaterials(ctx, chunk)
			if err != nil {
				return nil, err
			}
			for _, r := range rows {
				market[r.TypeID] = r.Market.Bool
			}
		}
	}
	var historical map[int64]float64
	if outputDays > 0 {
		historical, err = p.outputHistory(ctx, outputDays, materials)
		if err != nil {
			return nil, err
		}
	}
	jita := map[int64]db.ListReproWatcherStationBestsRow{}
	if forgeFresh && (outputDays == 0 || s.CourierValuePct > 0) {
		ids := materials
		if outputDays > 0 {
			ids = typeIDs
		} else if s.CourierValuePct > 0 {
			ids = sortedUnique(append(slices.Clone(typeIDs), materials...))
		}
		for _, chunk := range chunks(ids, quoteChunk) {
			rows, err := p.queries.ListReproWatcherStationBests(ctx, db.ListReproWatcherStationBestsParams{
				LocationID: jitaStation, TypeIds: chunk,
			})
			if err != nil {
				return nil, err
			}
			for _, r := range rows {
				jita[r.TypeID] = r
			}
		}
	}
	adjusted := map[int64]float64{}
	if out.Ranked && s.TaxPct > 0 {
		for _, chunk := range chunks(materials, quoteChunk) {
			rows, err := p.queries.ListAdjustedPrices(ctx, chunk)
			if err != nil {
				return nil, err
			}
			for _, r := range rows {
				if r.AdjustedPrice > 0 {
					adjusted[r.TypeID] = r.AdjustedPrice
				}
			}
		}
	}

	figures := make(map[int64]typeFigures, len(candidates))
	for _, c := range candidates {
		row := c.row
		if !active[row.TypeID] {
			continue
		}
		eff := s.efficiency(c.ore, c.gas)
		kind := "Scrapmetal"
		switch {
		case c.gas:
			kind = "Compressed gas"
		case c.ore:
			kind = "Ore"
		}
		fig := typeFigures{effPct: eff, effKind: kind, historyDays: outputDays}
		if out.Ranked {
			outQuotes := map[int64]float64{}
			for _, o := range outputs[row.TypeID] {
				if !market[o.materialID] {
					continue // not a market-traded type: zero value, flagged
				}
				b := jita[o.materialID]
				price := b.BestSell
				if outputDays > 0 {
					price = historical[o.materialID]
				} else if s.OutputSide == sideBuy {
					price = b.BestBuy
				}
				if price > 0 {
					outQuotes[o.materialID] = price
				}
			}
			jitaRow := jita[row.TypeID]
			fig.calc = computeRepro(calcInput{
				VolumeM3:     row.Volume,
				Portion:      row.PortionSize,
				EffPct:       eff,
				Outputs:      outputs[row.TypeID],
				Output:       outQuotes,
				Adjusted:     adjusted,
				TaxPct:       s.TaxPct,
				CourierISK:   s.CourierISK,
				CourierM3:    s.CourierM3,
				CourierPct:   s.CourierValuePct,
				JitaBuy:      jitaRow.BestBuy,
				JitaBuyKnown: jitaRow.BestBuy > 0,
			})
			if fig.calc.Lot == 0 {
				continue // a physics gap (no volume or portion): not rankable
			}
			fig.priced = true
			fig.missing = fig.calc.MissingOutputs
			for _, id := range fig.missing {
				if !market[id] {
					fig.nonMarket = append(fig.nonMarket, id)
				} else if outputDays > 0 {
					// Never substitute zero or a spot price for missing trades.
					fig.priced = false
				}
			}
		}
		figures[row.TypeID] = fig
	}

	rows, err := p.rank(ctx, s, raws, candidates, figures, out)
	if err != nil {
		return nil, err
	}
	out.Rows = rows
	return out, nil
}

// rank turns per-item figures and per-region raw quotes into the page
// rows: one per (item, region), the chosen margin side subtracted from
// the break-even, best deals first.
func (p *page) rank(ctx context.Context, s settings, raws map[bookKey]*rawBests,
	candidates []candidate, figures map[int64]typeFigures, out *runOutcome) ([]resultRow, error) {

	byType := make(map[int64]candidate, len(candidates))
	for _, c := range candidates {
		byType[c.row.TypeID] = c
	}
	regionNames := make(map[int64]string)
	regionName := func(id int64) string {
		if name, ok := regionNames[id]; ok {
			return name
		}
		name, _ := p.deps.MarketRegionName(ctx, id)
		if name == "" {
			name = fmt.Sprintf("Region #%d", id)
		}
		regionNames[id] = name
		return name
	}
	// Rank compact records first: the large region × item search should
	// not resolve stations or format amounts for discarded rows.
	type match struct {
		key              bookKey
		name, regionName string
		profit           float64
		ranked           bool
	}
	matches := make([]match, 0, len(raws))
	for key, best := range raws {
		fig, ok := figures[key.typeID]
		if !ok {
			continue
		}
		raw := best.sell
		if quoteDays(s.RawSide) > 0 {
			raw = best.average
		} else if s.RawSide == sideBuy {
			raw = best.buy
		}
		if raw > 0 {
			matches = append(matches, match{key, byType[key.typeID].row.Name, regionName(key.region), fig.calc.BreakEvenPerUnit - raw, fig.priced})
		}
	}
	sort.Slice(matches, func(i, j int) bool {
		a, b := matches[i], matches[j]
		if a.ranked != b.ranked {
			return a.ranked
		}
		if a.ranked && a.profit != b.profit {
			return a.profit > b.profit
		}
		if a.name != b.name {
			return a.name < b.name
		}
		return a.regionName < b.regionName
	})
	if len(matches) > rowCap {
		matches = matches[:rowCap]
		out.Truncated = true
	}
	// The places the winning orders sat, labelled in one pass.
	placeMemo := map[int64]module.PlaceRef{}
	place := func(loc int64) string {
		if loc == 0 {
			return ""
		}
		ref := p.deps.StationRef(ctx, placeMemo, loc)
		return ref.Name
	}
	// Material names for the yield tooltips, cache only: the page
	// never fetches at render, and a name the caches have not seen
	// yet shows as its id until the workers resolve it.
	var named []int64
	for _, m := range matches {
		for _, y := range figures[m.key.typeID].calc.Yields {
			named = append(named, y.MaterialID)
		}
	}
	names := p.deps.CachedTypeNames(ctx, sortedUnique(named))
	tooltips := make(map[int64]*valueTooltip)

	rows := make([]resultRow, 0, len(matches))
	for _, m := range matches {
		key := m.key
		best, fig := raws[key], figures[key.typeID]
		row := resultRow{TypeID: key.typeID, RegionID: key.region, Name: m.name, RegionName: m.regionName, ProfitPct: "—"}
		if best.average > 0 {
			row.Average = formatUnit(best.average)
		}
		row.Buy, row.BuyPlace = quoteCell(best.buy, place(best.buyLoc))
		row.Sell, row.SellPlace = quoteCell(best.sell, place(best.sellLoc))
		if fig.priced {
			// A source price below break-even buys the output
			// for less than it is worth; above it, the trade
			// loses. Zero (no quote on that side) colours nothing.
			be := fig.calc.BreakEvenPerUnit
			row.BuyGood, row.BuyBad = best.buy > 0 && best.buy < be, best.buy > 0 && best.buy > be
			row.SellGood, row.SellBad = best.sell > 0 && best.sell < be, best.sell > 0 && best.sell > be
		}
		if !fig.priced {
			if fig.historyDays > 0 {
				row.Flags = append(row.Flags, "missing output trade history")
			}
			row.Value, row.BreakEven, row.Profit = "—", "—", "—"
			rows = append(rows, row)
			continue
		}
		profit := m.profit
		row.OutputValue = fig.calc.ValuePerUnit
		row.BreakEvenValue = fig.calc.BreakEvenPerUnit
		row.Value = formatUnit(fig.calc.ValuePerUnit)
		row.BreakEven = formatUnit(fig.calc.BreakEvenPerUnit)
		row.Profit = formatUnit(profit)
		if fig.calc.ValuePerUnit > 0 {
			row.ProfitPct = fmt.Sprintf("%.2f%%", profit/fig.calc.ValuePerUnit*100)
		}
		row.ProfitGood = profit > 0
		if len(fig.missing) > 0 {
			row.Flags = append(row.Flags, "unpriced output")
		}
		if fig.calc.TaxIncomplete {
			row.Flags = append(row.Flags, "tax estimate incomplete")
		}
		if fig.calc.CourierIncomplete {
			row.Flags = append(row.Flags, "courier % without a Jita buy")
		}
		if _, ok := tooltips[key.typeID]; !ok {
			tooltips[key.typeID] = tooltip(names, fig)
		}
		row.Tooltip = tooltips[key.typeID]
		rows = append(rows, row)
	}
	return rows, nil
}

type valueTooltip struct {
	Heading string
	Items   []tooltipItem
	Summary string
}

type tooltipItem struct {
	Name, Quantity, Price string
}

// Quantities are per reprocessing lot, prices per output unit, and
// the summary is per input unit, just like the results table.
func tooltip(names map[int64]string, fig typeFigures) *valueTooltip {
	tip := &valueTooltip{
		Heading: fmt.Sprintf("%s at %s%% · Reprocess unit: %s",
			fig.effKind, formatRate(fig.effPct), esi.FormatInt(fig.calc.Lot)),
		Items: make([]tooltipItem, 0, len(fig.calc.Yields)),
	}
	if fig.historyDays > 0 {
		tip.Heading += fmt.Sprintf(" · The Forge %dD avg", fig.historyDays)
	}
	for _, y := range fig.calc.Yields {
		item := tooltipItem{Name: typeName(names, y.MaterialID), Quantity: esi.FormatInt(y.Quantity)}
		switch {
		case slices.Contains(fig.nonMarket, y.MaterialID):
			item.Price = "not on the market, zero value"
		case y.UnitPrice <= 0:
			item.Price = "no Jita quote"
		default:
			item.Price = formatUnit(y.UnitPrice)
		}
		tip.Items = append(tip.Items, item)
	}
	var sb strings.Builder
	fmt.Fprintf(&sb, "Value %s ISK/unit", formatUnit(fig.calc.ValuePerUnit))
	if fig.calc.TaxPerUnit > 0 {
		fmt.Fprintf(&sb, " after %s ISK tax", formatUnit(fig.calc.TaxPerUnit))
	}
	if fig.calc.CourierPerUnit > 0 {
		fmt.Fprintf(&sb, " · Courier %s ISK/unit", formatUnit(fig.calc.CourierPerUnit))
	}
	sb.WriteString(".")
	tip.Summary = sb.String()
	return tip
}

func (p *page) candidates(ctx context.Context, s settings, cat *catalog, queryGroups []int64, groupSet map[int64]bool) ([]candidate, error) {
	var catalogRows []db.ListReproWatcherCatalogRow
	if len(queryGroups) > 0 {
		var err error
		catalogRows, err = p.queries.ListReproWatcherCatalog(ctx, queryGroups)
		if err != nil {
			return nil, err
		}
	}
	seen := make(map[int64]bool, len(catalogRows))
	out := make([]candidate, 0, len(catalogRows))
	for _, row := range catalogRows {
		if !groupSet[row.MarketGroupID] && !cat.toggleWanted(s, row.MarketGroupID, row.Name) {
			continue
		}
		if !s.tierOn(tierKey(row.MetaGroupID)) {
			continue
		}
		seen[row.TypeID] = true
		ore, gas := cat.family(row.MarketGroupID)
		out = append(out, candidate{row: row, ore: ore, gas: gas})
	}
	if len(s.Items) == 0 {
		return out, nil
	}
	// Individually picked types join the pool — the ticked groups and
	// tiers still apply to everything else, but a hand-picked item is
	// wanted even when its group was not ticked.
	itemRows, err := p.queries.ListReproWatcherCatalogByTypes(ctx, s.Items)
	if err != nil {
		return nil, err
	}
	for _, row := range itemRows {
		if seen[row.TypeID] || !s.tierOn(tierKey(row.MetaGroupID)) {
			continue
		}
		seen[row.TypeID] = true
		ore, gas := cat.family(row.MarketGroupID)
		out = append(out, candidate{row: db.ListReproWatcherCatalogRow{
			TypeID: row.TypeID, Name: row.Name, MarketGroupID: row.MarketGroupID,
			Volume: row.Volume, PortionSize: row.PortionSize, MetaGroupID: row.MetaGroupID,
		}, ore: ore, gas: gas})
	}
	return out, nil
}

// candidate is one catalog row that survived the group and tier
// filters, with its refine-class flags.
type candidate struct {
	row      db.ListReproWatcherCatalogRow
	ore, gas bool
}

func (p *page) outputMap(ctx context.Context, typeIDs []int64) (map[int64][]outputQty, error) {
	out := make(map[int64][]outputQty, len(typeIDs))
	for _, chunk := range chunks(typeIDs, quoteChunk) {
		rows, err := p.queries.ListReprocessingOutputsForTypes(ctx, chunk)
		if err != nil {
			return nil, err
		}
		for _, r := range rows {
			if r.Quantity > 0 {
				out[r.TypeID] = append(out[r.TypeID], outputQty{materialID: r.MaterialTypeID, perPortion: r.Quantity})
			}
		}
	}
	return out, nil
}

func (p *page) resolveLocations(ctx context.Context, ids []int64) ([]int64, []string, error) {
	var keep []int64
	var notes []string
	for _, id := range sortedUnique(ids) {
		if module.IsStructureID(id) {
			_, err := p.queries.GetReproWatcherPublicStructure(ctx, id)
			switch {
			case errors.Is(err, pgx.ErrNoRows):
				notes = append(notes, fmt.Sprintf("Structure #%d is no longer on the public docking list: skipped.", id))
			case err != nil:
				return nil, nil, err
			default:
				keep = append(keep, id)
			}
			continue
		}
		if _, err := p.queries.GetSDEStation(ctx, id); err != nil {
			if errors.Is(err, pgx.ErrNoRows) {
				notes = append(notes, fmt.Sprintf("Station #%d is not in the SDE: skipped.", id))
				continue
			}
			return nil, nil, err
		}
		keep = append(keep, id)
	}
	return keep, notes, nil
}

// rawBests gathers each (item, region) pair's best raw sell and buy:
// the top book's rank-0 orders for selected regions, then the sweep's
// per-location bests for selected places, which count even when the
// winning order never made the region's top book.
func (p *page) rawBests(ctx context.Context, regions, locations, typeIDs []int64, securities []string) (map[bookKey]*rawBests, error) {
	raws := map[bookKey]*rawBests{}
	mix := func(region, typeID, side int64, price float64, loc int64) {
		key := bookKey{region: region, typeID: typeID}
		b := raws[key]
		if b == nil {
			b = &rawBests{}
			raws[key] = b
		}
		if side == 0 {
			if price > 0 && (b.sell == 0 || price < b.sell) {
				b.sell, b.sellLoc = price, loc
			}
		} else if price > 0 && price > b.buy {
			b.buy, b.buyLoc = price, loc
		}
	}
	for _, chunk := range chunks(typeIDs, quoteChunk) {
		if len(regions) > 0 {
			rows, err := p.queries.ListReproWatcherRegionBests(ctx, db.ListReproWatcherRegionBestsParams{
				RegionIds: regions, TypeIds: chunk, Securities: securities,
			})
			if err != nil {
				return nil, err
			}
			for _, r := range rows {
				mix(r.RegionID, r.TypeID, r.IsBuyOrder, r.Price, r.LocationID)
			}
		}
		if len(locations) > 0 {
			rows, err := p.queries.ListReproWatcherLocationBests(ctx, db.ListReproWatcherLocationBestsParams{
				LocationIds: locations, TypeIds: chunk, Securities: securities,
			})
			if err != nil {
				return nil, err
			}
			for _, r := range rows {
				mix(r.RegionID, r.TypeID, r.Side, r.Price, r.LocationID)
			}
		}
	}
	return raws, nil
}

// typeName reads a material's name from the cache batch; an
// unresolved id renders as its id, never a live fetch.
func typeName(names map[int64]string, id int64) string {
	if name := names[id]; name != "" {
		return name
	}
	return fmt.Sprintf("Type #%d", id)
}

// settingsRegions resolves the profile's region selection to the
// regions the market actually sweeps, deduplicated.
func (p *page) settingsRegions(ctx context.Context, s settings) []int64 {
	allowed := p.deps.MarketAllRegions(ctx)
	if s.AllRegions {
		return allowed
	}
	return filterRegions(s.Regions, allowed)
}

func tierKey(metaGroupID int64) string {
	switch k := itemsheet.MetaTier(int(metaGroupID)).Key; k {
	case "t1", "t2", "faction", "storyline", "deadspace", "officer":
		return k
	default:
		return "other" // Tech III, Abyssal and anything newer
	}
}

func filterRegions(ids, allowed []int64) []int64 {
	set := make(map[int64]bool, len(allowed))
	for _, id := range allowed {
		set[id] = true
	}
	out := make([]int64, 0, len(ids))
	for _, id := range ids {
		if set[id] && !slices.Contains(out, id) {
			out = append(out, id)
		}
	}
	return out
}

func sortedUnique(ids []int64) []int64 {
	out := slices.Clone(ids)
	slices.Sort(out)
	return slices.Compact(out)
}

// sortedUniqueKeys lists a set of ids in order.
func sortedUniqueKeys(set map[int64]bool) []int64 {
	out := make([]int64, 0, len(set))
	for id := range set {
		out = append(out, id)
	}
	slices.Sort(out)
	return out
}

func chunks(ids []int64, size int) [][]int64 {
	var out [][]int64
	for len(ids) > size {
		out = append(out, ids[:size:size])
		ids = ids[size:]
	}
	if len(ids) > 0 {
		out = append(out, ids)
	}
	return out
}

// freshStamp reports whether a sweep stamp is inside the serve window:
// twice the region's own sweep gate, plus the margin that keeps a
// sweep in flight from reading as stale.
func freshStamp(at time.Time, hub bool) bool {
	gate := outerSweepGate
	if hub {
		gate = hubSweepGate
	}
	return !at.IsZero() && time.Since(at) <= 2*gate+bookServeMargin
}

// formatUnit renders one ISK-per-unit figure: full house format for
// big numbers, four trimmed decimals for the cents-level ones where a
// rounding to whole ISK would hide the deals.
func formatUnit(v float64) string {
	if v >= 100 || v <= -100 {
		return esi.FormatISK(v)
	}
	s := strings.TrimRight(strings.TrimRight(fmt.Sprintf("%.4f", v), "0"), ".")
	if s == "-0" {
		s = "0"
	}
	return s
}

func quoteCell(price float64, loc string) (string, string) {
	if price <= 0 {
		return "—", ""
	}
	return esi.FormatISK(price), loc
}

func plural(n int, word string) string {
	if n == 1 {
		return fmt.Sprintf("%d %s", n, word)
	}
	return fmt.Sprintf("%d %ss", n, word)
}

func pluralWord(n int, one, many string) string {
	if n == 1 {
		return one
	}
	return many
}
