package reactionplan

import (
	"errors"
	"math"
	"testing"
)

// The Ferrogel chain from the SDE: one composite over four simple
// reactions over moon materials and fuel blocks.
func ferrogelBook() Book {
	f := func(formula, product, qty int64, cat Category, mats ...Material) *Formula {
		return &Formula{FormulaTypeID: formula, ProductTypeID: product, ProductQuantity: qty, TimeSeconds: 10800, MaxRuns: 1000, Category: cat, Materials: mats}
	}
	const (
		ferrogel, ferrofluid, hexite, hyperflurite, prometium = 16683, 16669, 16665, 16666, 17960
		dysprosium, hafnium, chromium, platinum, promethium   = 16650, 16648, 16641, 16644, 16652
		vanadium, cadmium, hydrogenFB, nitrogenFB, oxygenFB   = 16642, 16643, 4246, 4051, 4312
	)
	return Book{
		ferrogel:     f(46213, ferrogel, 400, Composite, Material{ferrofluid, 100}, Material{hydrogenFB, 5}, Material{prometium, 100}, Material{hexite, 100}, Material{hyperflurite, 100}),
		ferrofluid:   f(46172, ferrofluid, 200, Simple, Material{dysprosium, 100}, Material{hafnium, 100}, Material{hydrogenFB, 5}),
		hexite:       f(46174, hexite, 200, Simple, Material{nitrogenFB, 5}, Material{chromium, 100}, Material{platinum, 100}),
		hyperflurite: f(46175, hyperflurite, 200, Simple, Material{promethium, 100}, Material{vanadium, 100}, Material{nitrogenFB, 5}),
		prometium:    f(46184, prometium, 200, Simple, Material{promethium, 100}, Material{oxygenFB, 5}, Material{cadmium, 100}),
	}
}

// TestReactionMath pins the money math: rig and hull factors by
// security band, per-job rounding, chain netting and excess, job
// splitting, slot filling and the screener's profit figures. A wrong
// factor here misprices every reaction silently.
func TestReactionMath(t *testing.T) {
	near := func(name string, got, want float64) {
		t.Helper()
		if math.Abs(got-want) > 1e-6*math.Max(1, math.Abs(want)) {
			t.Errorf("%s = %v, want %v", name, got, want)
		}
	}
	tatara := Facility{Hull: TataraTypeID, MERig: RigT2, TERig: RigT2, Band: Null, SCI: 0.05, Tax: 0.01}
	near("null T2 material factor", tatara.MaterialFactor(), 1-0.024*1.1)
	near("Tatara null T2 time factor, Reactions V", tatara.TimeFactor(5), 0.75*0.8*(1-0.24*1.1))
	athanorLow := Facility{Hull: AthanorTypeID, MERig: RigT1, TERig: RigT1, Band: Low}
	near("low T1 material factor", athanorLow.MaterialFactor(), 0.98)
	near("Athanor low T1 time factor, Reactions 0", athanorLow.TimeFactor(0), 0.8)
	near("fee rate", tatara.FeeRate(), 0.05+0.01+0.04)
	if q := Quantity(100, 1, 0.98); q != 98 {
		t.Errorf("Quantity(100, 1, 0.98) = %d, want 98 (float noise must not round up)", q)
	}
	if q := Quantity(1, 3, 0.5); q != 3 {
		t.Errorf("Quantity(1, 3, 0.5) = %d, want 3 (at least one unit per run)", q)
	}
	if err := (Facility{Hull: TataraTypeID, Band: BandOf(0.5, false)}).Validate(); !errors.Is(err, ErrHighsec) {
		t.Errorf("highsec facility: err = %v, want ErrHighsec", err)
	}
	if s := Slots(5, 5); s != MaxSlotsPerCharacter {
		t.Errorf("Slots(5, 5) = %d, want 11", s)
	}

	book := ferrogelBook()
	opt := Options{Facility: tatara, ReactionsLevel: 5}
	p, err := Build(book, 16683, 1, opt)
	if err != nil {
		t.Fatal(err)
	}
	hex := p.Nodes[16665]
	if hex.Need != 98 || hex.Runs != 1 || hex.Excess != 102 {
		t.Errorf("Hexite need/runs/excess = %d/%d/%d, want 98/1/102", hex.Need, hex.Runs, hex.Excess)
	}
	if n := p.Nodes[16652].Need; n != 196 {
		t.Errorf("Promethium need = %d, want 196 (two simple reactions share it)", n)
	}
	if hex.Depth != 1 || p.Nodes[16641].Depth != 2 {
		t.Errorf("depths = %d/%d, want 1/2", hex.Depth, p.Nodes[16641].Depth)
	}

	// Stock nets intermediates, running output nets the target.
	netted, _ := Build(book, 16683, 1, Options{Facility: tatara, ReactionsLevel: 5,
		Stock: map[int64]int64{16665: 150, 16683: 999}, Running: map[int64]int64{16666: 50}})
	if h := netted.Nodes[16665]; h.FromStock != 98 || h.Runs != 0 || netted.Nodes[16641].Need != 0 {
		t.Errorf("Hexite from stock = %d runs %d, Chromium need %d; want 98, 0, 0", h.FromStock, h.Runs, netted.Nodes[16641].Need)
	}
	if r := netted.Nodes[16683]; r.Runs != 1 {
		t.Errorf("target runs = %d, want 1 (stock of the target never nets it)", r.Runs)
	}
	if h := netted.Nodes[16666]; h.FromRunning != 50 || h.Runs != 1 {
		t.Errorf("Hyperflurite from running = %d runs %d, want 50, 1", h.FromRunning, h.Runs)
	}

	// Buying a family stops the chain at it.
	bought, _ := Build(book, 16683, 1, Options{Facility: tatara, Choices: Choices{BuyCategory: map[Category]bool{Simple: true}, Override: map[int64]bool{16665: true}}})
	if bought.Nodes[16666].Formula != nil || bought.Nodes[16665].Formula == nil {
		t.Error("Simple: Buy with a React override on Hexite: want Hyperflurite bought, Hexite reacted")
	}

	// A 23h cap splits 40 runs into 14+13+13; rounding is per job.
	cap23 := Options{Facility: tatara, ReactionsLevel: 5, MaxJobSeconds: 23 * 3600}
	split, _ := Build(book, 16665, 40, cap23)
	if js := split.Nodes[16665].Jobs; len(js) != 2 || js[0] != (Job{Runs: 14, Count: 1, Seconds: 66770}) || js[1].Runs != 13 || js[1].Count != 2 {
		t.Errorf("40 runs at 23h: jobs = %+v, want 14x1, 13x2", js)
	}
	if n := split.Nodes[16641].Need; n != 1364+2*1266 {
		t.Errorf("Chromium over split jobs = %d, want %d", n, 1364+2*1266)
	}
	par, _ := Build(book, 16665, 2, Options{Facility: tatara, ReactionsLevel: 5, Slots: 4, MinSplitSeconds: 3600})
	if js := par.Nodes[16665].Jobs; len(js) != 1 || js[0].Count != 2 || js[0].Runs != 1 {
		t.Errorf("2 runs, 4 free slots, 1h minimum: jobs = %+v, want 1 run x2", js)
	}
	fill, err := FillSlots(book, 16665, 1, 86400, InOrder, cap23)
	if err != nil || fill.TargetRuns != 18 {
		t.Errorf("fill one slot for a day: runs = %d (%v), want 18", fill.TargetRuns, err)
	}
	// From scratch the composite waits for the simple stage, so fewer
	// runs fit than in a standing chain; stock of every intermediate
	// removes the wait.
	scratch, _ := FillSlots(book, 16683, 5, 2*86400, InOrder, cap23)
	standing, _ := FillSlots(book, 16683, 5, 2*86400, SideBySide, cap23)
	if scratch.TargetRuns >= standing.TargetRuns || Makespan(scratch, 5, InOrder) > 2*86400 {
		t.Errorf("fill 5 slots for 2 days: in order %d runs (%ds), side by side %d; want fewer in order, inside the window",
			scratch.TargetRuns, Makespan(scratch, 5, InOrder), standing.TargetRuns)
	}
	stocked := cap23
	stocked.Stock = map[int64]int64{16665: 1e6, 16666: 1e6, 17960: 1e6, 16669: 1e6}
	if covered, _ := FillSlots(book, 16683, 5, 2*86400, InOrder, stocked); covered.TargetRuns <= scratch.TargetRuns {
		t.Errorf("fill with the intermediates in stock: %d runs, want more than %d", covered.TargetRuns, scratch.TargetRuns)
	}

	// The screener's slot-day of Hexite with every input bought.
	pr := Pricing{
		Input:        map[int64]float64{16641: 1100, 16644: 2100, 4051: 12000},
		Output:       map[int64]float64{16665: 3000},
		Adjusted:     map[int64]float64{16641: 1000, 16644: 2000, 4051: 10000},
		Volume:       map[int64]float64{16641: 0.05, 16644: 0.05, 4051: 5, 16665: 1},
		OutputBroker: 0.01, SalesTax: 0.02,
	}
	e := Screen(book[16665], tatara, 5, pr)
	if e.OutputUnits != 3600 || e.SlotSeconds != 85848 || !e.FeesKnown {
		t.Errorf("screen units/seconds/fees known = %d/%d/%v, want 3600/85848/true", e.OutputUnits, e.SlotSeconds, e.FeesKnown)
	}
	near("input cost", e.InputCost, 1753*1100+1753*2100+88*12000)
	near("job fees", e.JobFees, 18*350000*0.10)
	near("net profit", e.NetProfit, 10476000-6665600-630000)
	near("net margin %", e.NetMarginPct, 3180400.0/10476000*100)
	near("ISK/slot/day", e.ISKPerSlotDay, 3180400.0*86400/85848)
	near("input m3", e.InputM3, 1753*0.05*2+88*5)
	d := DemandOf(3600, 1800)
	near("days of volume", d.DaysOfVolume, 2)
	near("share of 7d %", d.ShareOf7dPct, 2.0/7*100)
}

func TestCapRunsAndMakespanLargeInt64(t *testing.T) {
	// Zero/negative TimeSeconds or tf must return without hanging.
	f := &Formula{TimeSeconds: 0, MaxRuns: 50}
	if got := capRuns(f, 1.0, 3600); got != 50 {
		t.Fatalf("capRuns(TimeSeconds=0) = %d, want 50", got)
	}
	f2 := &Formula{TimeSeconds: 180, MaxRuns: 50}
	if got := capRuns(f2, 0, 3600); got != 50 {
		t.Fatalf("capRuns(tf=0) = %d, want 50", got)
	}

	// Makespan comparator must handle >math.MaxInt32 differences cleanly.
	p := &Plan{
		Reacted: []int64{1, 2},
		Nodes: map[int64]*Node{
			1: {Depth: 0, Jobs: []Job{{Count: 1, Seconds: 5_000_000_000}}},
			2: {Depth: 0, Jobs: []Job{{Count: 1, Seconds: 100}}},
		},
	}
	if got := Makespan(p, 2, InOrder); got != 5_000_000_000 {
		t.Fatalf("Makespan = %d, want 5000000000", got)
	}
}
