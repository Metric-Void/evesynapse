package reactions

import (
	"context"
	"math"
	"net/http"
	"slices"
	"sort"
	"strconv"

	"evesynapse/internal/app/module"
	db "evesynapse/internal/db/sqlc"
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
	TypeID      int64
	Name        string
	Category    string
	CatKey      string
	PerRun      string
	Input       string
	Fees        string
	Output      string
	Margin      string
	MarginSort  float64
	Profit      float64
	ProfitText  string
	SlotDay     string
	SlotDaySort float64
	Good        bool
	Priced      bool
	Traded      bool
	Sellable    bool
	Demand      string
	DemandSort  float64
	Share       string
	Trend       string
	TrendKey    string
	Href        string
}

var screenSorts = []pill{
	{Key: "slotday", Label: "ISK / slot / day"},
	{Key: "margin", Label: "Net Margin %"},
	{Key: "profit", Label: "Net Profit"},
	{Key: "demand", Label: "Daily ISK Traded (7d)"},
}

func handleScreener(deps module.Deps) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		ctx := r.Context()
		q := r.URL.Query()
		p := newPageCtx(ctx, deps, q, screenerPath)
		data := &PageData{ShellData: deps.PageShell(ctx), Ctx: p, Screener: buildScreener(ctx, p)}
		deps.Render(ctx, w, http.StatusOK, "reactions.html", data)
	}
}

func buildScreener(ctx context.Context, p *pageCtx) *screenerView {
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

	outputs := map[int64]bool{}
	products := make([]int64, 0, len(p.g.formulas))
	for _, f := range p.g.formulas {
		outputs[f.ProductTypeID] = true
		products = append(products, f.ProductTypeID)
	}
	in, out, prices := p.unitPrices(ctx, p.g.typeIDs(), outputs)
	pr := p.pricing(ctx, in, out)
	demand := map[int64]db.ListReactionDemandRow{}
	if rows, err := p.deps.DB().ListReactionDemand(ctx, db.ListReactionDemandParams{RegionID: p.RegionID, TypeIds: products}); err == nil {
		for _, r := range rows {
			demand[r.TypeID] = r
		}
	}
	uses, _ := strconv.ParseInt(p.q.Get("uses"), 10, 64)
	if p.g.names[uses] == "" {
		uses = 0
	} else {
		v.Uses, v.UsesName = itoa(uses), p.g.name(uses)
		v.UsesClear = p.href(screenerPath, map[string]string{"cat": p.q.Get("cat"), "minisk": p.q.Get("minisk"), "sort": p.q.Get("sort")})
	}
	tf := p.Facility.Fac.TimeFactor(p.Level)
	for _, f := range p.g.formulas {
		if cat != "" && f.Category != cat {
			continue
		}
		if uses != 0 && !slices.ContainsFunc(f.Materials, func(m reactionplan.Material) bool { return m.TypeID == uses }) {
			continue
		}
		d := demand[f.ProductTypeID]
		if minISK > 0 && d.IskTraded7d < float64(minISK) {
			v.Hidden++
			continue
		}
		e := reactionplan.Screen(f, p.Facility.Fac, p.Level, pr)
		runs := float64(reactionplan.RunsPerDay(f, tf))
		row := screenRow{
			TypeID:   f.ProductTypeID,
			Name:     p.g.name(f.ProductTypeID),
			Category: f.Category.Label(),
			CatKey:   string(f.Category),
			PerRun:   "x" + esi.FormatInt(f.ProductQuantity) + " / run · " + dur(reactionplan.Seconds(f.TimeSeconds, 1, tf)),
			Priced:   len(e.Missing) == 0 && e.FeesKnown,
			Href:     p.href(plannerPath, map[string]string{"target": itoa(f.ProductTypeID)}),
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
		} else {
			v.Unpriced++
		}
		row.Demand = "No trades"
		if d.IskTraded7d > 0 {
			row.Demand = isk(d.IskTraded7d) + "/d"
			row.DemandSort = d.IskTraded7d
			row.Traded = true
		}
		// Sellable: one slot-day of output fits in what the market
		// trades in a week. A thinner market's price cannot be
		// reached at that volume, so the row ranks after the rest.
		if dm := reactionplan.DemandOf(e.OutputUnits, d.AvgVol7d); dm.Known {
			row.Share = groupedPct(dm.ShareOf7dPct) + " of 7d volume"
			row.Sellable = dm.ShareOf7dPct <= 100
		}
		if row.Priced && !row.Sellable {
			v.Thin++
		}
		if ip, ok := prices[f.ProductTypeID]; ok {
			if vt, ok := markethistory.ReadValueTrend(ip.Mark, d.TradedAvg7d, d.TradedAvg30d, d.MaTrendPct, d.Volatility30d); ok && vt.Label != "" {
				row.Trend, row.TrendKey = vt.Label, trendKey(vt.Label)
			}
		}
		v.Rows = append(v.Rows, row)
	}
	key := func(r screenRow) float64 {
		switch sortKey {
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
