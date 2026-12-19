package reactionplan

import "evesynapse/internal/tradefees"

// Pricing is what the money figures need. Unit prices come from the
// pricing engine on the page's chosen basis; a missing or zero price
// is a gap, never zero ISK.
type Pricing struct {
	Input    map[int64]float64 // unit price paid for an input
	Output   map[int64]float64 // unit price the output sells at
	Volume   map[int64]float64 // m3 per unit
	Adjusted map[int64]float64 // CCP adjusted prices: the job fee basis only
	// InputBroker applies when inputs are bought by buy order (0 when
	// bought from sell orders); OutputBroker when the output is sold
	// by sell order (0 when sold into buy orders).
	InputBroker  float64
	OutputBroker float64
	SalesTax     float64
	ISKPerM3     float64 // hauling rate; 0 = no hauling cost
}

// Economics is a plan's money, volume and time.
type Economics struct {
	OutputUnits   int64
	InputCost     float64 // every bought input at its input price, broker included
	JobFees       float64
	FeesKnown     bool // false when an input lacks an adjusted price
	Revenue       float64
	SalesFees     float64 // broker and sales tax on the sale
	Hauling       float64
	NetProfit     float64
	NetMarginPct  float64 // net profit over net sale proceeds
	SlotSeconds   int64
	ISKPerSlotDay float64
	InputM3       float64
	OutputM3      float64
	Compression   float64 // input m3 over output m3
	ExcessValue   float64 // excess intermediates at input prices
	Missing       []int64 // inputs or output without a price
}

// evaluate prices a plan before job fees: what it buys (gross need,
// before stock), the EIV of its jobs (JobFees holds EIV until finish)
// and what its target output sells for.
func evaluate(p *Plan, pr Pricing) Economics {
	var e Economics
	e.FeesKnown = true
	for _, id := range p.Bought {
		n := p.Nodes[id]
		price := pr.Input[id]
		if price <= 0 {
			e.Missing = append(e.Missing, id)
		}
		e.InputCost += float64(n.Need) * price * (1 + pr.InputBroker)
		e.InputM3 += float64(n.Need) * pr.Volume[id]
	}
	for _, id := range p.Reacted {
		n := p.Nodes[id]
		eiv, ok := EIV(n.Formula, n.Runs, pr.Adjusted)
		if !ok {
			e.FeesKnown = false
		}
		e.JobFees += eiv
		if id != p.Root && n.Excess > 0 {
			e.ExcessValue += float64(n.Excess) * pr.Input[id]
		}
	}
	root := p.Nodes[p.Root]
	e.OutputUnits = root.Produced
	out := pr.Output[p.Root]
	if out <= 0 {
		e.Missing = append(e.Missing, p.Root)
	}
	e.Revenue = float64(e.OutputUnits) * out
	e.SalesFees = e.Revenue - tradefees.SellProceeds(e.Revenue, pr.OutputBroker, pr.SalesTax)
	e.OutputM3 = float64(e.OutputUnits) * pr.Volume[p.Root]
	if e.OutputM3 > 0 {
		e.Compression = e.InputM3 / e.OutputM3
	}
	e.Hauling = pr.ISKPerM3 * (e.InputM3 + e.OutputM3)
	e.SlotSeconds = p.SlotSeconds
	return e
}

// finish applies the facility's fee rate to the summed EIV (evaluate
// leaves JobFees as EIV) and fills the profit figures.
func (e Economics) finish(fac Facility) Economics {
	e.JobFees *= fac.FeeRate()
	proceeds := e.Revenue - e.SalesFees
	e.NetProfit = proceeds - e.InputCost - e.JobFees - e.Hauling
	if proceeds > 0 {
		e.NetMarginPct = e.NetProfit / proceeds * 100
	}
	if e.SlotSeconds > 0 {
		e.ISKPerSlotDay = e.NetProfit / (float64(e.SlotSeconds) / 86400)
	}
	return e
}

// Price prices a plan in a facility: inputs, job fees, sale, hauling
// and the profit figures.
func Price(p *Plan, fac Facility, pr Pricing) Economics {
	return evaluate(p, pr).finish(fac)
}

// Demand is how a batch compares with the market's traded volume.
type Demand struct {
	DaysOfVolume float64 // batch units over average daily volume (7d)
	ShareOf7dPct float64 // batch units over seven days' volume, percent
	Known        bool
}

// DemandOf compares a batch of units with the 7-day average daily
// volume. Unknown when the market has no volume on file.
func DemandOf(units int64, avgDailyVolume7d float64) Demand {
	if avgDailyVolume7d <= 0 {
		return Demand{}
	}
	d := float64(units) / avgDailyVolume7d
	return Demand{DaysOfVolume: d, ShareOf7dPct: d / 7 * 100, Known: true}
}

// BuyAll is the screener's choice: every input is bought.
func BuyAll() Choices {
	m := make(map[Category]bool, len(Categories))
	for _, c := range Categories {
		m[c] = true
	}
	return Choices{BuyCategory: m}
}

// RunsPerDay is how many runs of a formula one slot finishes in a
// day (at least one).
func RunsPerDay(f *Formula, timeFactor float64) int64 {
	per := float64(f.TimeSeconds) * timeFactor
	if per <= 0 {
		return 1
	}
	return max(1, int64(86400/per))
}

// Screen prices one slot-day of a formula with every input bought:
// the screener's row. Stock, running jobs and job caps do not apply.
func Screen(f *Formula, fac Facility, reactionsLevel int, pr Pricing) Economics {
	return ScreenWithOptions(f, Options{Facility: fac, ReactionsLevel: reactionsLevel}, pr)
}

// ScreenWithOptions prices one slot-day of a formula using the options'
// facility, including product-specific exact fitting factors when present.
// It returns the zero Economics when the exact fit cannot resolve the product.
func ScreenWithOptions(f *Formula, opt Options, pr Pricing) Economics {
	opt.Choices = BuyAll()
	_, tf, ok := opt.ProductFactor(f.ProductTypeID)
	if !ok {
		return Economics{}
	}
	runs := RunsPerDay(f, tf)
	p, err := Build(Book{f.ProductTypeID: f}, f.ProductTypeID, runs, opt)
	if err != nil {
		return Economics{}
	}
	return Price(p, opt.Facility, pr)
}
