package reactions

import (
	"context"
	"html/template"
	"math"
	"net/http"
	"slices"
	"sort"
	"strconv"

	"evesynapse/internal/app/module"
	"evesynapse/internal/esi"
	"evesynapse/internal/markethistory"
	"evesynapse/internal/reactionplan"
)

// screenerView is the Screener page: every formula ranked by what one
// slot earns in a day with every input bought.
type screenerView struct {
	Cats      []pill
	MinISK    []markethistory.ISKFloorChoice
	Sorts     []pill
	Rows      []screenRow
	Unpriced  int
	Thin      int
	Hidden    int
	Formulas  int
	SortLabel string
	// UsesName and UsesClear: the list is narrowed to the formulas
	// that consume one type (a market page's link).
	Uses      string
	UsesName  string
	UsesClear string
}

// pill is a filter or sort choice rendered as a link or option.
type pill struct {
	Key, Label, Href string
	On               bool
}

// screenRow is one formula's slot-day.
type screenRow struct {
	TypeID           int64
	Name             string
	Category         string
	CatKey           string
	PerRun           string
	Input            string
	Fees             string
	Output           string
	Margin           string
	MarginSort       float64
	Profit           float64
	ProfitText       string
	SlotDay          string
	SlotDaySort      float64
	Good             bool
	ChainSlotDay     string
	ChainSlotDaySort float64
	ChainGood        bool
	ChainPriced      bool
	HasChain         bool
	Priced           bool
	Traded           bool
	Sellable         bool
	Demand           string
	DemandSort       float64
	Share            string
	Trend            string
	TrendKey         string
	SparkCard        template.HTML
	Href             string
	uses             []int64
	iskTraded7d      float64
}

var screenSorts = []pill{
	{Key: "slotday", Label: "ISK / slot / day"},
	{Key: "chain", Label: "Chain ISK / slot / day"},
	{Key: "margin", Label: "Net Margin %"},
	{Key: "profit", Label: "Net Profit"},
	{Key: "demand", Label: "Daily ISK Traded (7d)"},
}

func handleScreener(deps module.Deps) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		ctx := r.Context()
		q := r.URL.Query()
		p := newPageCtx(ctx, deps, q, screenerPath)
		defer p.closeExact()
		data := &PageData{ShellData: deps.PageShell(ctx), Ctx: p, Screener: buildScreener(ctx, p)}
		deps.Render(ctx, w, http.StatusOK, "reactions.html", data)
	}
}

func buildScreener(ctx context.Context, p *pageCtx) *screenerView {
	p.savePrefs(ctx, "", "", "", false, false, false)
	v := &screenerView{Formulas: len(p.g.formulas)}
	cat := reactionplan.Category(p.q.Get("cat"))
	if cat.Label() == "" {
		cat = ""
	}
	v.Cats = append(v.Cats, pill{Key: "", Label: "All formulas", Href: p.href(screenerPath, map[string]string{"cat": "", "minisk": p.q.Get("minisk"), "sort": p.q.Get("sort"), "uses": p.q.Get("uses")}), On: cat == ""})
	for _, c := range reactionplan.Categories {
		v.Cats = append(v.Cats, pill{Key: string(c), Label: c.Label(), Href: p.href(screenerPath, map[string]string{"cat": string(c), "minisk": p.q.Get("minisk"), "sort": p.q.Get("sort"), "uses": p.q.Get("uses")}), On: c == cat})
	}
	floorParam := p.q.Get("minisk")
	if floorParam == "" {
		floorParam = "0"
	}
	v.MinISK = markethistory.ISKFloorChoices(floorParam)
	minISK, _ := markethistory.ResolveMinISK(floorParam, p.RegionID)
	sortKey := p.q.Get("sort")
	for _, s := range screenSorts {
		s.On = s.Key == sortKey || (sortKey == "" && s.Key == "slotday")
		if s.On {
			v.SortLabel = s.Label
		}
		v.Sorts = append(v.Sorts, s)
	}

	uses, _ := strconv.ParseInt(p.q.Get("uses"), 10, 64)
	if p.g.names[uses] == "" {
		uses = 0
	} else {
		v.Uses, v.UsesName = itoa(uses), p.g.name(uses)
		v.UsesClear = p.href(screenerPath, map[string]string{"cat": p.q.Get("cat"), "minisk": p.q.Get("minisk"), "sort": p.q.Get("sort")})
	}

	fac := p.Facility.Fac
	ck := screenCacheKey{
		deps: p.deps, regionID: p.RegionID,
		hull: fac.Hull, band: fac.Band, meRig: fac.MERig, teRig: fac.TERig, sci: fac.SCI, tax: fac.Tax,
		inBasis: p.InBasis, outBasis: p.OutBasis, level: p.Level, haul: p.Haul,
		broker: p.broker, salesTax: p.salesTax,
	}
	baseOpt := reactionplan.Options{Facility: fac, ReactionsLevel: p.Level, ProductFactors: p.productFacility()}
	buildRows := func() ([]screenRow, int) {
		outputs := map[int64]bool{}
		for _, f := range p.g.formulas {
			outputs[f.ProductTypeID] = true
		}
		in, out, _ := p.unitPrices(ctx, p.g.typeIDs(), outputs)
		pr := p.pricing(ctx, in, out)
		demand := reactionDemand(ctx, p.deps, p.RegionID, p.g)
		chainOpt := reactionplan.Options{Facility: fac, ReactionsLevel: p.Level, Slots: 1, ProductFactors: p.productFacility()}
		built := make([]screenRow, 0, len(p.g.formulas))
		omitted := 0
		for _, f := range p.g.formulas {
			_, tf, ok := baseOpt.ProductFactor(f.ProductTypeID)
			if !ok {
				// Exact fit cannot resolve this product: omit its estimate
				// instead of flattening it to legacy tier factors.
				omitted++
				continue
			}
			d := demand[f.ProductTypeID]
			e := reactionplan.ScreenWithOptions(f, baseOpt, pr)
			runsInt := reactionplan.RunsPerDay(f, tf)
			runs := float64(runsInt)
			matIDs := make([]int64, 0, len(f.Materials))
			hasSub := false
			for _, m := range f.Materials {
				matIDs = append(matIDs, m.TypeID)
				if p.g.book[m.TypeID] != nil {
					hasSub = true
				}
			}
			row := screenRow{
				TypeID:           f.ProductTypeID,
				Name:             p.g.name(f.ProductTypeID),
				Category:         f.Category.Label(),
				CatKey:           string(f.Category),
				PerRun:           "x" + esi.FormatInt(f.ProductQuantity) + " / run · " + dur(reactionplan.Seconds(f.TimeSeconds, 1, tf)),
				Priced:           len(e.Missing) == 0 && e.FeesKnown,
				ChainSlotDay:     "-",
				ChainSlotDaySort: math.Inf(-1),
				HasChain:         hasSub,
				uses:             matIDs,
				iskTraded7d:      d.IskTraded7d,
			}
			row.Input = isk(e.InputCost / runs)
			row.Fees = "-"
			if e.FeesKnown {
				row.Fees = isk(e.JobFees / runs)
			}
			row.Output = "-"
			if pr.Output[f.ProductTypeID] > 0 {
				row.Output = isk(e.Revenue / runs)
			}
			row.Margin, row.SlotDay, row.ProfitText = "-", "-", "-"
			row.MarginSort, row.SlotDaySort, row.Profit = math.Inf(-1), math.Inf(-1), math.Inf(-1)
			if row.Priced {
				row.Margin = signedPct(e.NetMarginPct)
				row.MarginSort = e.NetMarginPct
				row.SlotDay = isk(e.ISKPerSlotDay)
				row.SlotDaySort = e.ISKPerSlotDay
				row.Profit = e.NetProfit / runs
				row.ProfitText = isk(row.Profit)
				row.Good = e.NetProfit > 0
			}
			if hasSub {
				if cplan, err := reactionplan.Build(p.g.book, f.ProductTypeID, runsInt, chainOpt); err == nil {
					ce := reactionplan.Price(cplan, fac, pr)
					if len(ce.Missing) == 0 && ce.FeesKnown {
						row.ChainPriced = true
						row.ChainSlotDay = isk(ce.ISKPerSlotDay)
						row.ChainSlotDaySort = ce.ISKPerSlotDay
						row.ChainGood = ce.NetProfit > 0
					}
				}
			} else if row.Priced {
				row.ChainSlotDaySort = row.SlotDaySort
			}
			row.Demand = "No trades"
			if d.IskTraded7d > 0 {
				row.Demand = isk(d.IskTraded7d) + "/d"
				row.DemandSort = d.IskTraded7d
				row.Traded = true
			}
			if dm := reactionplan.DemandOf(e.OutputUnits, d.AvgVol7d); dm.Known {
				row.Share = groupedPct(dm.ShareOf7dPct) + " of 7d volume"
				row.Sellable = dm.ShareOf7dPct <= 100
			}
			if d.Signal != "" {
				row.Trend, row.TrendKey = d.Signal, trendKey(d.Signal)
			}
			built = append(built, row)
		}
		return built, omitted
	}
	var allRows []screenRow
	var omitted int
	if p.Facility.ExactFit {
		// Exact factors are product-specific and tied to the saved rig
		// revision, so bypass the facility-tier cache.
		allRows, omitted = buildRows()
	} else {
		allRows = cachedScreenRows(ck, func() []screenRow {
			rows, _ := buildRows()
			return rows
		})
	}
	if omitted > 0 {
		p.Facility.Note = "Exact rig fit: " + plural(omitted, "formula") + " unsupported by this fitting omitted."
	}

	var sparkKeys []module.SparkKey
	for _, row := range allRows {
		if cat != "" && row.CatKey != string(cat) {
			continue
		}
		if uses != 0 && !slices.Contains(row.uses, uses) {
			continue
		}
		if minISK > 0 && row.iskTraded7d < float64(minISK) {
			v.Hidden++
			continue
		}
		if !row.Priced {
			v.Unpriced++
		} else if !row.Sellable {
			v.Thin++
		}
		row.Href = p.href(plannerPath, map[string]string{"target": itoa(row.TypeID)})
		v.Rows = append(v.Rows, row)
		if row.Trend != "" {
			sparkKeys = append(sparkKeys, module.SparkKey{RegionID: p.RegionID, TypeID: row.TypeID})
		}
	}
	if len(sparkKeys) > 0 {
		sparks := p.deps.PriceSparks(ctx, sparkKeys)
		for i := range v.Rows {
			if card := sparks[module.SparkKey{RegionID: p.RegionID, TypeID: v.Rows[i].TypeID}]; card != "" {
				v.Rows[i].SparkCard = card
			}
		}
	}
	key := func(r screenRow) float64 {
		switch sortKey {
		case "chain":
			return r.ChainSlotDaySort
		case "margin":
			return r.MarginSort
		case "profit":
			return r.Profit
		case "demand":
			return r.DemandSort
		}
		return r.SlotDaySort
	}
	// Priced rows whose slot-day sells within a week rank first, then
	// priced rows on thinner markets, then the rest.
	tier := func(r screenRow) int {
		switch {
		case r.Priced && r.Sellable:
			return 0
		case r.Priced:
			return 1
		}
		return 2
	}
	sort.SliceStable(v.Rows, func(i, j int) bool {
		if ti, tj := tier(v.Rows[i]), tier(v.Rows[j]); ti != tj {
			return ti < tj
		}
		return key(v.Rows[i]) > key(v.Rows[j])
	})
	return v
}

// trendKey is the value read label's colour class.
func trendKey(label string) string {
	switch label {
	case "Supported", "Rebound":
		return "good"
	case "Stretched", "Falling":
		return "warn"
	case "Discount", "Pullback":
		return "info"
	}
	return "flat"
}

func signedPct(v float64) string {
	s := pct(v, 1)
	if v > 0 {
		s = "+" + s
	}
	return s
}
