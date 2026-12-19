package reactionplan

import (
	"cmp"
	"errors"
	"math"
	"slices"
)

// ProductFactor is one product's material and time factors in a facility.
// Time is the combined hull and rig time factor before the Reactions skill
// reduction.
type ProductFactor struct {
	Material float64
	Time     float64
}

// ProductFacility resolves product-specific factors from an exact saved
// fitting. ok=false means the exact fit cannot resolve that product; callers
// must omit the reaction line rather than flattening it to tier estimates.
type ProductFacility interface {
	FactorForProduct(productTypeID int64) (ProductFactor, bool)
}

func validProductFactor(f ProductFactor) bool {
	ok := func(v float64) bool { return v > 0 && !math.IsNaN(v) && !math.IsInf(v, 0) }
	return ok(f.Material) && ok(f.Time)
}

// Source looks up the formula that makes a product; nil when none.
type Source interface {
	FormulaFor(productTypeID int64) *Formula
}

// Book is an in-memory Source keyed by product type ID.
type Book map[int64]*Formula

// FormulaFor implements Source.
func (b Book) FormulaFor(productTypeID int64) *Formula { return b[productTypeID] }

// Choices says which reactable inputs are reacted in-house rather
// than bought: a per-product override wins over its family's default.
// The zero value reacts everything.
type Choices struct {
	BuyCategory map[Category]bool
	Override    map[int64]bool // product -> true react, false buy
}

// React reports whether a reactable input is reacted.
func (c Choices) React(f *Formula) bool {
	if v, ok := c.Override[f.ProductTypeID]; ok {
		return v
	}
	return !c.BuyCategory[f.Category]
}

// Options are the inputs a plan needs besides the target.
type Options struct {
	Facility       Facility
	ReactionsLevel int
	Choices        Choices
	// ProductFactors, when non-nil, replaces the legacy uniform Facility
	// tier factors with product-specific exact fitting factors. Products
	// it cannot resolve are omitted instead of falling back to tiers.
	ProductFactors ProductFacility
	// Stock on hand nets intermediates and bought inputs (never the
	// target itself). Running is output already in flight: it nets
	// every reacted product, the target included.
	Stock   map[int64]int64
	Running map[int64]int64
	// MaxJobSeconds caps one job's length (a login cadence); 0 = no
	// cap. With Slots and MinSplitSeconds set, a stage with fewer
	// jobs than free slots is split further while each job stays at
	// least MinSplitSeconds long.
	MaxJobSeconds   int64
	MinSplitSeconds int64
	Slots           int
}

// Job is a group of identical jobs.
type Job struct {
	Runs    int64
	Count   int
	Seconds int64 // one job's length
}

// Node is one product in a plan, shared by every parent that uses it.
type Node struct {
	TypeID      int64
	Formula     *Formula // set when reacted in-house
	Reactable   bool     // a formula exists (the page offers React or Buy)
	Unsupported bool     // exact fit omitted this reaction; treated as bought
	Category    Category // family when reactable
	Depth       int      // longest path from the target
	Need        int64    // units the parents need (the target: its output)
	FromStock   int64
	FromRunning int64
	Runs        int64 // reacted: runs still to start
	Produced    int64 // reacted: Runs x units per run
	Excess      int64 // reacted: units made beyond the net need
	ToBuy       int64 // bought: units to buy after stock
	Jobs        []Job
	Seconds     int64   // reacted: slot-seconds over all jobs
	Inputs      []int64 // reacted: input product IDs, formula order
}

// Plan is a reaction chain for one target.
type Plan struct {
	Root        int64
	TargetRuns  int64
	Nodes       map[int64]*Node
	Reacted     []int64 // parents before inputs
	Bought      []int64 // in order of first use
	JobCount    int
	SlotSeconds int64
}

// ErrNoFormula: the target is not a reaction product.
var ErrNoFormula = errors.New("no reaction formula makes this product")

// ProductFactor returns the material factor and the time factor including
// the Reactions skill reduction for one product.
func (o Options) ProductFactor(productTypeID int64) (material, timeFactor float64, ok bool) {
	if o.ProductFactors != nil {
		f, ok := o.ProductFactors.FactorForProduct(productTypeID)
		if !ok || !validProductFactor(f) {
			return 0, 0, false
		}
		level := min(max(o.ReactionsLevel, 0), 5)
		return f.Material, f.Time * (1 - 0.04*float64(level)), true
	}
	return o.Facility.MaterialFactor(), o.Facility.TimeFactor(o.ReactionsLevel), true
}

const maxDepth = 8

// Build plans runs of the target's formula and every input reacted
// under the choices, netting stock and running output, splitting
// jobs and rounding materials per job.
func Build(src Source, root, runs int64, opt Options) (*Plan, error) {
	rf := src.FormulaFor(root)
	if rf == nil {
		return nil, ErrNoFormula
	}
	if runs < 1 {
		runs = 1
	}
	p := &Plan{Root: root, TargetRuns: runs, Nodes: make(map[int64]*Node)}
	rootMat, rootTime, ok := opt.ProductFactor(root)
	if !ok {
		return nil, ErrUnsupportedFacility
	}
	matF := map[int64]float64{root: rootMat}
	timeF := map[int64]float64{root: rootTime}
	var order []int64 // discovery order
	onStack := make(map[int64]bool)
	var discover func(f *Formula, depth int)
	discover = func(f *Formula, depth int) {
		onStack[f.ProductTypeID] = true
		defer delete(onStack, f.ProductTypeID)
		n := p.Nodes[f.ProductTypeID]
		for _, m := range f.Materials {
			if !slices.Contains(n.Inputs, m.TypeID) {
				n.Inputs = append(n.Inputs, m.TypeID)
			}
			if _, seen := p.Nodes[m.TypeID]; !seen {
				c := &Node{TypeID: m.TypeID}
				if mf := src.FormulaFor(m.TypeID); mf != nil {
					c.Reactable, c.Category = true, mf.Category
					if !onStack[m.TypeID] && depth+1 < maxDepth && opt.Choices.React(mf) {
						if mat, tf, ok := opt.ProductFactor(m.TypeID); ok {
							c.Formula = mf
							matF[m.TypeID], timeF[m.TypeID] = mat, tf
						} else {
							// Exact fit cannot resolve this product: omit the
							// reaction line and treat the product as bought.
							c.Reactable, c.Unsupported = false, true
						}
					}
				}
				p.Nodes[m.TypeID] = c
				order = append(order, m.TypeID)
				if c.Formula != nil {
					discover(c.Formula, depth+1)
				}
			}
		}
	}
	p.Nodes[root] = &Node{TypeID: root, Formula: rf, Reactable: true, Category: rf.Category}
	discover(rf, 0)

	// Depth is the longest reacted path from the target, so every
	// parent sits at a smaller depth than its inputs.
	for pass, changed := 0, true; changed && pass <= len(p.Nodes); pass++ {
		changed = false
		for _, n := range p.Nodes {
			if n.Formula == nil {
				continue
			}
			for _, in := range n.Inputs {
				if c := p.Nodes[in]; c.Depth < n.Depth+1 {
					c.Depth, changed = n.Depth+1, true
				}
			}
		}
	}
	levels := map[int][]*Node{}
	maxLevel := 0
	for _, id := range append([]int64{root}, order...) {
		n := p.Nodes[id]
		if n.Formula != nil {
			levels[n.Depth] = append(levels[n.Depth], n)
			maxLevel = max(maxLevel, n.Depth)
		} else {
			p.Bought = append(p.Bought, id)
		}
	}

	p.Nodes[root].Need = runs * rf.ProductQuantity
	for d := 0; d <= maxLevel; d++ {
		level := levels[d]
		jobs := make([]int64, len(level))
		for i, n := range level {
			tf := timeF[n.TypeID]
			net := n.Need
			if n.TypeID != root {
				n.FromStock = min(net, max(0, opt.Stock[n.TypeID]))
				net -= n.FromStock
			}
			n.FromRunning = min(net, max(0, opt.Running[n.TypeID]))
			net -= n.FromRunning
			q := max(1, n.Formula.ProductQuantity)
			n.Runs = (net + q - 1) / q
			n.Produced = n.Runs * q
			n.Excess = n.Produced - net
			if n.Runs > 0 {
				c := capRuns(n.Formula, tf, opt.MaxJobSeconds)
				jobs[i] = (n.Runs + c - 1) / c
			}
			p.Reacted = append(p.Reacted, n.TypeID)
		}
		splitToSlots(level, jobs, timeF, opt)
		for i, n := range level {
			mf, tf := matF[n.TypeID], timeF[n.TypeID]
			n.Jobs = distribute(n.Formula, n.Runs, jobs[i], tf)
			for _, g := range n.Jobs {
				n.Seconds += g.Seconds * int64(g.Count)
				p.JobCount += g.Count
				for _, m := range n.Formula.Materials {
					p.Nodes[m.TypeID].Need += Quantity(m.Quantity, g.Runs, mf) * int64(g.Count)
				}
			}
			p.SlotSeconds += n.Seconds
		}
	}
	for _, id := range p.Bought {
		n := p.Nodes[id]
		n.FromStock = min(n.Need, max(0, opt.Stock[id]))
		n.ToBuy = n.Need - n.FromStock
	}
	return p, nil
}

// capRuns is the most runs one job may hold: the formula's cap and
// the longest job allowed.
func capRuns(f *Formula, tf float64, maxJobSeconds int64) int64 {
	c := int64(math.MaxInt64)
	if f.MaxRuns > 0 {
		c = f.MaxRuns
	}
	if maxJobSeconds > 0 && f.TimeSeconds > 0 && tf > 0 {
		r := max(1, int64(float64(maxJobSeconds)/(float64(f.TimeSeconds)*tf)))
		for r > 1 && Seconds(f.TimeSeconds, r, tf) > maxJobSeconds {
			r--
		}
		for r < math.MaxInt64 {
			next := Seconds(f.TimeSeconds, r+1, tf)
			if next <= 0 || next > maxJobSeconds {
				break
			}
			r++
		}
		c = min(c, r)
	}
	return c
}

// splitToSlots splits one stage's jobs further while the stage has
// fewer jobs than free slots and the shortest resulting job stays at
// least MinSplitSeconds long. The longest job splits first.
func splitToSlots(level []*Node, jobs []int64, timeF map[int64]float64, opt Options) {
	if opt.Slots <= 0 || opt.MinSplitSeconds <= 0 {
		return
	}
	total := int64(0)
	for _, j := range jobs {
		total += j
	}
	for total < int64(opt.Slots) {
		best, bestLen := -1, int64(0)
		for i, n := range level {
			if jobs[i] == 0 || jobs[i] >= n.Runs {
				continue
			}
			tf := timeF[n.TypeID]
			shortest := n.Runs / (jobs[i] + 1)
			if Seconds(n.Formula.TimeSeconds, shortest, tf) < opt.MinSplitSeconds {
				continue
			}
			if l := Seconds(n.Formula.TimeSeconds, (n.Runs+jobs[i]-1)/jobs[i], tf); l > bestLen {
				best, bestLen = i, l
			}
		}
		if best < 0 {
			return
		}
		jobs[best]++
		total++
	}
}

// distribute spreads runs over n jobs as evenly as runs allow.
func distribute(f *Formula, runs, n int64, tf float64) []Job {
	if runs <= 0 || n <= 0 {
		return nil
	}
	n = min(n, runs)
	base, extra := runs/n, runs%n
	var out []Job
	if extra > 0 {
		out = append(out, Job{Runs: base + 1, Count: int(extra), Seconds: Seconds(f.TimeSeconds, base+1, tf)})
	}
	if n-extra > 0 {
		out = append(out, Job{Runs: base, Count: int(n - extra), Seconds: Seconds(f.TimeSeconds, base, tf)})
	}
	return out
}

// Fits reports whether a plan's jobs pack into slots within window
// seconds each (first fit, longest job first). Stages are treated as
// running side by side, which is how a standing chain runs.
// Stages says how a chain's stages share time. InOrder is a chain
// started from what is on hand: a stage starts when the stage below it
// has finished, so the stages' times add up; a stage that stock or
// running jobs already cover has no jobs and adds nothing. SideBySide
// is a standing chain whose lower stages ran in an earlier window: all
// stages run at once and share the slots.
type Stages int

const (
	InOrder Stages = iota
	SideBySide
)

// Makespan is how long a plan's jobs take on slots: each job goes to
// the least loaded slot, longest job first. In order, each stage
// (depth) is scheduled on its own and the stages' times add up.
func Makespan(p *Plan, slots int, stages Stages) int64 {
	if slots <= 0 {
		return math.MaxInt64
	}
	byDepth := map[int][]int64{}
	deepest := 0
	for _, id := range p.Reacted {
		n := p.Nodes[id]
		d := n.Depth
		if stages == SideBySide {
			d = 0
		}
		for _, g := range n.Jobs {
			for range g.Count {
				byDepth[d] = append(byDepth[d], g.Seconds)
			}
		}
		deepest = max(deepest, d)
	}
	total := int64(0)
	for d := deepest; d >= 0; d-- {
		lens := byDepth[d]
		if len(lens) == 0 {
			continue
		}
		slices.SortFunc(lens, func(a, b int64) int { return cmp.Compare(b, a) })
		load := make([]int64, min(slots, len(lens)))
		for _, l := range lens {
			i := 0
			for k := range load {
				if load[k] < load[i] {
					i = k
				}
			}
			load[i] += l
		}
		total += slices.Max(load)
	}
	return total
}

// Fits reports whether a plan's jobs finish on slots within window
// seconds under the stages model.
func Fits(p *Plan, slots int, window int64, stages Stages) bool {
	return window > 0 && Makespan(p, slots, stages) <= window
}

// ErrWindowTooShort: not even one run of the chain fits the slots
// and window.
var ErrWindowTooShort = errors.New("one run of this chain does not fit the free slots in that window")

// FillSlots finds the most target runs whose whole chain finishes on
// slots within window seconds under the stages model, and plans them. When even one run does not
// fit, it returns the one-run plan with ErrWindowTooShort.
func FillSlots(src Source, root int64, slots int, window int64, stages Stages, opt Options) (*Plan, error) {
	one, err := Build(src, root, 1, opt)
	if err != nil {
		return nil, err
	}
	if !Fits(one, slots, window, stages) {
		return one, ErrWindowTooShort
	}
	lo, best := int64(1), one
	hi := int64(2)
	for hi <= 1<<20 {
		p, _ := Build(src, root, hi, opt)
		if !Fits(p, slots, window, stages) {
			break
		}
		lo, best = hi, p
		hi *= 2
	}
	for hi-lo > 1 {
		mid := lo + (hi-lo)/2
		p, _ := Build(src, root, mid, opt)
		if Fits(p, slots, window, stages) {
			lo, best = mid, p
		} else {
			hi = mid
		}
	}
	return best, nil
}
