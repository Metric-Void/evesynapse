// Package buildplan is the industry build planner's engine: it expands
// a product into the tree of everything needed to build it, applies
// the EVE manufacturing formulae at each step, nets off what the
// pilot already holds, and prices what is left to buy. It is pure:
// the planner page supplies the recipes, blueprints, stock and
// prices, and it does no I/O of its own.
package buildplan

import (
	"errors"
	"fmt"
	"math"
	"sort"

	"evesynapse/internal/esi"
	"evesynapse/internal/reactionplan"
)

// ---------------------------------------------------------------------------
// Industry build planner: BOM expansion over the local
// SDE industry tables (schema 011), priced from the market guide
// cache and measured against the user's owned blueprints and
// stockpiles. The engine below is pure, it reads no database and
// makes no calls; the handler feeds it. Formulae follow the
// canonical EVE manufacturing model:
//
//   - material per node: ceil(baseQty × runs × (1 − ME/100)), with
//     the floor that a base-1 material never drops below one unit
//     per run (so its total is at least the run count);
//   - ME applies at the node whose blueprint consumes the
//     material; child output comes in whole runs, so a child's
//     runs are ceil(shortfall / units-per-run) and the excess is
//     surplus, never fractional runs;
//   - job time: ceil(baseSeconds × runs × (1 − TE/100)).
// ---------------------------------------------------------------------------

// nodeCap bounds one expansion; past it the plan reports
// "too large" instead of grinding. Shared subtrees expand
// under every parent, so a capital tree reaches several
// thousand nodes; the cap clears that with room for supers.
const nodeCap = 12000

// maxDepth stops absurd nesting even below the node cap
// (real EVE chains are a handful of levels deep).
const maxDepth = 32

// ErrNotManufacturable marks a root product with no
// manufacturing blueprint in the local SDE.
var ErrNotManufacturable = errors.New("product has no manufacturing blueprint")

// ErrExactFactorsUnavailable marks a plan whose selected facility has
// exact rig slots but whose product-specific factors could not be
// resolved for a built node. It is never replaced by legacy scalar or
// tier estimates.
var ErrExactFactorsUnavailable = errors.New("exact facility factors unavailable")

// FacilityFactors are one built node's product-specific facility
// multipliers: structure role bonus composed with the rig bonuses
// applicable to that node's product. The engine applies them to that
// node alone; siblings and descendants keep their own factors.
type FacilityFactors struct {
	Material float64
	Time     float64
	Cost     float64
}

// ExactFactorResolver supplies product-specific exact factors for one
// built node. A non-nil error (including an unsupported product or
// fit) fails the plan; the engine never falls back to scalar legacy
// tiers when this resolver is set.
type ExactFactorResolver func(productTypeID int64) (FacilityFactors, error)

// Blueprint is one manufacturable product's recipe: the
// schema-011 blueprint row plus its materials and required skills.
type Blueprint struct {
	BlueprintTypeID    int64
	ProductTypeID      int64
	ProductQuantity    int64 // units produced per run, >= 1
	MaxProductionLimit int64
	TimeSeconds        int64 // base seconds per run, before TE
	Materials          []Material
	Skills             []SkillReq
	// Reaction marks a reaction formula: it runs in a refinery under
	// Input.Reaction, with no ME or TE (formulas cannot be
	// researched).
	Reaction bool
}

// Material is one per-run input of a blueprint.
type Material struct {
	TypeID   int64
	Quantity int64 // base units per run, before ME
}

// SkillReq is one manufacturing skill requirement.
type SkillReq struct {
	TypeID int64
	Level  int64
}

// Source supplies blueprints by product type. The handler's
// source reads the SDE tables with a per-render memo; tests serve
// fixtures from a map.
type Source interface {
	BlueprintForProduct(productTypeID int64) (*Blueprint, bool)
}

// OwnedBlueprint is the best owned copy of one blueprint type: ME
// and TE percentages as ESI reports them (ME 0-10, TE 0-20).
type OwnedBlueprint struct {
	ME int
	TE int
}

// Input is everything Build needs besides the recipe
// source. Stock is the aggregate on-hand per type across the
// user's characters; Build copies it before allocating (the
// caller's map is never mutated).
type Input struct {
	Runs       int64
	MEOverride map[int64]int // blueprint type ID → ME 0-10
	Owned      map[int64]OwnedBlueprint
	Stock      map[int64]int64
	Prices     map[int64]esi.MarketPrice // market-guide cache; nil = no prices at all
	// CostIndex is the build system's manufacturing index
	// (0 = unknown: job fees stay unknown, never zero-filled).
	// Adjusted prices the job-fee base per type; a type without
	// one leaves its node's fee unknown.
	CostIndex float64
	Adjusted  map[int64]float64
	// Facility factors are the legacy scalar build structure bonuses
	// (engineering-complex role bonus × rig tier bonus): multipliers on
	// material quantities, job time, and job cost applied to every
	// manufacturing node. Zero means no facility (×1), an NPC station.
	// When ExactManufacturing is set it supersedes these fields for
	// manufacturing nodes.
	FacilityMatFactor  float64
	FacilityTimeFactor float64
	FacilityCostFactor float64
	// ExactManufacturing resolves product-specific exact manufacturing
	// factors per built node when the selected structure has exact rig
	// slots. It is never mixed with legacy scalar manufacturing factors:
	// every manufactured node must resolve, including children, and an
	// error rejects the plan rather than reusing the root's factors.
	ExactManufacturing ExactFactorResolver
	// ExactReaction resolves product-specific exact reaction factors per
	// built reaction node. When nil, legacy Input.Reaction scalar factors
	// apply. It never falls back to legacy factors when set.
	ExactReaction ExactFactorResolver
	// FacilityTax is the facility's tax as a fraction of the
	// estimated item value (NPCFacilityTax at an NPC station, the
	// owner's rate at a player structure). AlphaClone adds the
	// Alpha clone tax; the caller knows whose clone installs the
	// job, the engine does not. See JobFee.
	FacilityTax float64
	AlphaClone  bool
	// Reaction is the refinery reaction formulas run in, a second
	// facility beside the build structure.
	Reaction ReactionFacility
}

// ReactionFacility is the refinery a plan's reaction nodes run in:
// its material and time factors (the time factor carries the
// Reactions skill), the system's reaction cost index (0 = unknown:
// fees stay unknown) and the facility tax, a fraction. CostFactor is
// optional and zero means 1 (legacy tier refineries have no cost rig).
type ReactionFacility struct {
	MatFactor  float64
	TimeFactor float64
	CostFactor float64
	CostIndex  float64
	Tax        float64
}

// Node is one node of the expansion tree: an item the plan
// needs, either built (Blueprint set) or bought (a leaf).
type Node struct {
	TypeID      int64
	Depth       int
	BasePerRun  int64 // per-run qty in the consuming blueprint (0 for the root)
	RequiredQty int64 // units the plan needs here (root: the target output)
	Have        int64 // allocated from stock (0 for the root)
	Shortfall   int64 // RequiredQty − Have (leaf: to buy; build: to produce)

	Blueprint   *Blueprint // nil → buy leaf
	Runs        int64      // build runs (build nodes)
	ProducedQty int64      // Runs × units per run (build nodes)
	SurplusQty  int64      // ProducedQty − Shortfall
	ME          int
	TE          int
	MESource    string // "override" | "owned" | "assumed"
	TimeSeconds int64  // build nodes: total job seconds for its runs
	// FacilityMatFactor, FacilityTimeFactor and FacilityCostFactor are
	// the effective multipliers applied to this node alone (exact
	// product-specific factors when resolved, else legacy scalar
	// facility factors; 1 when unmodified).
	FacilityMatFactor  float64
	FacilityTimeFactor float64
	FacilityCostFactor float64
	Cycle              bool // this item already appears above it: shown as a buy leaf
	DepthCapped        bool // expansion stopped at the depth cap

	UnitPrice    float64
	PriceKnown   bool
	LineCost     float64 // leaf: Shortfall × unit price; build: rolled-up buy cost beneath
	CostComplete bool    // false when some price beneath is unknown

	// Per-node buy-vs-build. BuildCost
	// is the recursive material cost (LineCost); the landed
	// cost adds JobCost beside it. BuyCost is Shortfall × unit
	// price; BvBDelta = BuyCost − BuildCost (positive =
	// building is cheaper). BvBApplicable is false for
	// blueprint-type products (ESI lists BPO prices, not BPC
	// contract prices).
	BuildCost     float64
	BuyCost       float64
	BvBDelta      float64
	BvBApplicable bool

	// JobCost is the installation fee for this node's runs:
	// ME-discounted direct materials at adjusted price times
	// the system index. JobKnown is false when the index is
	// unknown or any direct material lacks an adjusted price,
	// then JobCost is incomplete, never a real zero.
	// ResearchSaving is what researching this node's blueprint
	// to ME10 would save on its direct materials at current
	// prices; ResearchKnown is false when any direct material
	// cost is unknown. Leaves carry zeros with both known.
	JobCost        float64
	JobKnown       bool
	ResearchSaving float64
	ResearchKnown  bool

	Children []*Node
}

// ShopLine is one aggregated shopping-list entry: a leaf type
// the plan still has to buy, summed across the whole tree.
type ShopLine struct {
	TypeID     int64
	Quantity   int64
	UnitPrice  float64
	PriceKnown bool
	LineCost   float64
}

// Result is a finished expansion plus its totals.
type Result struct {
	Root          *Node
	TooLarge      bool
	TotalSeconds  int64 // sum of every build node's job time (sequential)
	Shopping      []ShopLine
	UnpricedLines int // shopping lines with no price data
}

// MaterialForRuns is the EVE material formula: the runs-adjusted,
// ME-discounted quantity for one material of one blueprint,
// integers throughout (ceil via +99). The base-1 floor keeps a
// 1-per-run material from ever discounting below one per run.
func MaterialForRuns(baseQty, runs int64, me int) int64 {
	if baseQty <= 0 || runs <= 0 {
		return 0
	}
	if me < 0 {
		me = 0
	}
	if me > 10 {
		me = 10
	}
	need := (baseQty*runs*int64(100-me) + 99) / 100
	if baseQty == 1 && need < runs {
		need = runs
	}
	return need
}

// MaterialForRunsFactored is MaterialForRuns with a facility
// material factor (structure + rig bonus) applied on top of the
// blueprint's own ME, as EVE applies it: one ceiling over the
// fully discounted quantity, same base-1 floor. A factor of 1
// (or an invalid one) is exactly MaterialForRuns.
func MaterialForRunsFactored(baseQty, runs int64, me int, factor float64) int64 {
	if factor <= 0 || factor == 1 {
		return MaterialForRuns(baseQty, runs, me)
	}
	if baseQty <= 0 || runs <= 0 {
		return 0
	}
	if me < 0 {
		me = 0
	}
	if me > 10 {
		me = 10
	}
	need := int64(math.Ceil(float64(baseQty) * float64(runs) * float64(100-me) / 100 * factor))
	if baseQty == 1 && need < runs {
		need = runs
	}
	return need
}

// JobSeconds is the EVE job-time formula for one build node.
func JobSeconds(baseSeconds, runs int64, te int) int64 {
	if baseSeconds <= 0 || runs <= 0 {
		return 0
	}
	if te < 0 {
		te = 0
	}
	if te > 20 {
		te = 20
	}
	return (baseSeconds*runs*int64(100-te) + 99) / 100
}

// UnitPrice picks the market-guide price for one type: the average
// price when usable, the adjusted price behind it. ok=false when
// the cache has nothing usable, callers say "no price data" and
// never price at an invented zero.
func UnitPrice(prices map[int64]esi.MarketPrice, typeID int64) (price float64, ok bool) {
	p, hit := prices[typeID]
	if !hit {
		return 0, false
	}
	if p.AveragePrice > 0 {
		return p.AveragePrice, true
	}
	if p.AdjustedPrice > 0 {
		return p.AdjustedPrice, true
	}
	return 0, false
}

// The fixed terms of a manufacturing job's cost (EVE University,
// "Manufacturing", Total job cost):
//
//	total job cost = EIV x ((system cost index x structure bonuses)
//	                        + facility tax + SCC surcharge + Alpha clone tax)
//
// EIV, the estimated item value, is the sum over the blueprint's
// materials of quantity x adjusted price, at ME0 and with no
// bonus applied: blueprint research and rigs lower what a job
// consumes, never what it is charged on. Structure bonuses
// multiply the system-index term only. The facility tax is a
// fixed 0.25% at an NPC station and whatever the owner set at a
// player structure; the SCC surcharge is a fixed 4%; the Alpha
// clone tax is 0.25%, charged to Alpha clones only.
const (
	SCCSurcharge   = 0.04
	NPCFacilityTax = 0.0025
	AlphaCloneTax  = 0.0025
)

// JobFee is the total job cost for an estimated item value: see
// the formula above. structureFactor is the structure's cost
// multiplier on the system index (1 at an NPC station);
// facilityTax is a fraction (NPCFacilityTax at an NPC station).
func JobFee(eiv, systemIndex, structureFactor, facilityTax float64, alphaClone bool) float64 {
	if structureFactor <= 0 {
		structureFactor = 1
	}
	rate := systemIndex*structureFactor + facilityTax + SCCSurcharge
	if alphaClone {
		rate += AlphaCloneTax
	}
	return eiv * rate
}

// Build expands the recipe for rootProductTypeID into a full
// plan. Allocation walks the tree pre-order (a node's own stock is
// claimed before its children are planned, materials in type-ID
// order), so a shared stockpile is never promised twice.
func Build(src Source, rootProductTypeID int64, in Input) (*Result, error) {
	rootBP, ok := src.BlueprintForProduct(rootProductTypeID)
	if !ok || rootBP == nil {
		return nil, ErrNotManufacturable
	}
	runs := max(in.Runs, 1)
	b := &builder{
		src:       src,
		overrides: in.MEOverride,
		owned:     in.Owned,
		stock:     make(map[int64]int64, len(in.Stock)),
		prices:    in.Prices,
		costIndex: in.CostIndex,
		adjusted:  in.Adjusted,
	}
	b.matFactor = in.FacilityMatFactor
	if b.matFactor <= 0 {
		b.matFactor = 1
	}
	b.timeFactor = in.FacilityTimeFactor
	if b.timeFactor <= 0 {
		b.timeFactor = 1
	}
	b.costFactor = in.FacilityCostFactor
	if b.costFactor <= 0 {
		b.costFactor = 1
	}
	b.facilityTax = in.FacilityTax
	if b.facilityTax < 0 {
		b.facilityTax = 0
	}
	b.alphaClone = in.AlphaClone
	b.reaction = in.Reaction
	if b.reaction.MatFactor <= 0 {
		b.reaction.MatFactor = 1
	}
	if b.reaction.TimeFactor <= 0 {
		b.reaction.TimeFactor = 1
	}
	if b.reaction.CostFactor <= 0 {
		b.reaction.CostFactor = 1
	}
	b.exactMfg = in.ExactManufacturing
	b.exactRx = in.ExactReaction
	for id, qty := range in.Stock {
		if qty > 0 {
			b.stock[id] = qty
		}
	}

	res := &Result{}
	root, err := b.expand(rootProductTypeID, rootBP, 0, 0, runs*QuantityPerRun(rootBP), true, nil)
	if err != nil {
		return nil, err
	}
	res.Root = root
	if b.tooLarge {
		res.TooLarge = true
		return res, nil
	}

	// Totals + shopping aggregator: one walk collects job time
	// and the per-type buy sums.
	shop := make(map[int64]*ShopLine)
	res.TotalSeconds = 0
	Walk(root, func(n *Node) {
		res.TotalSeconds += n.TimeSeconds
		if n.Blueprint == nil && n.Shortfall > 0 {
			line, ok := shop[n.TypeID]
			if !ok {
				line = &ShopLine{TypeID: n.TypeID, PriceKnown: true}
				shop[n.TypeID] = line
			}
			line.Quantity += n.Shortfall
		}
	})
	for _, line := range shop {
		if p, ok := UnitPrice(in.Prices, line.TypeID); ok {
			line.UnitPrice = p
			line.LineCost = p * float64(line.Quantity)
		} else {
			line.PriceKnown = false
			res.UnpricedLines++
		}
		res.Shopping = append(res.Shopping, *line)
	}
	sort.Slice(res.Shopping, func(i, j int) bool { return res.Shopping[i].TypeID < res.Shopping[j].TypeID })
	return res, nil
}

// Walk visits every node pre-order.
func Walk(n *Node, fn func(*Node)) {
	if n == nil {
		return
	}
	fn(n)
	for _, c := range n.Children {
		Walk(c, fn)
	}
}

// QuantityPerRun is a blueprint's units per run, defensive minimum 1.
func QuantityPerRun(bp *Blueprint) int64 {
	if bp == nil || bp.ProductQuantity < 1 {
		return 1
	}
	return bp.ProductQuantity
}

// builder carries one expansion's mutable state.
type builder struct {
	src       Source
	overrides map[int64]int
	owned     map[int64]OwnedBlueprint
	stock     map[int64]int64 // remaining on-hand per type
	prices    map[int64]esi.MarketPrice
	costIndex float64
	adjusted  map[int64]float64
	// Facility multipliers, normalized so 1 = no facility.
	matFactor  float64
	timeFactor float64
	costFactor float64
	// facilityTax and alphaClone are the remaining job-fee
	// terms (see JobFee).
	facilityTax float64
	alphaClone  bool
	reaction    ReactionFacility
	exactMfg    ExactFactorResolver
	exactRx     ExactFactorResolver
	nodes       int
	tooLarge    bool
}

// resolveME picks a node's ME/TE: an explicit override wins on ME,
// an owned copy supplies both otherwise, and the fallback is an
// unresearched blueprint (ME 0 / TE 0, "assumed"). An override over
// an owned copy keeps the copy's TE, it is the same physical
// blueprint, only hand-tuned.
func (b *builder) resolveME(bp *Blueprint) (me, te int, source string) {
	source = "assumed"
	if ob, ok := b.owned[bp.BlueprintTypeID]; ok {
		me, te, source = ob.ME, ob.TE, "owned"
	}
	if ov, ok := b.overrides[bp.BlueprintTypeID]; ok {
		me, source = ov, "override"
	}
	if me < 0 {
		me = 0
	}
	if me > 10 {
		me = 10
	}
	if te < 0 {
		te = 0
	}
	if te > 20 {
		te = 20
	}
	return me, te, source
}

// expand plans one node: typeID is needed in requiredQty units.
// bp is the type's blueprint when already resolved by the caller
// (nil = resolve here); path holds the ancestor product types for
// the cycle guard. Stock is claimed before children are planned.
func (b *builder) expand(typeID int64, bp *Blueprint, depth int, basePerRun, requiredQty int64, isRoot bool, path map[int64]bool) (*Node, error) {
	node := &Node{
		TypeID:             typeID,
		Depth:              depth,
		BasePerRun:         basePerRun,
		RequiredQty:        requiredQty,
		CostComplete:       true,
		FacilityMatFactor:  1,
		FacilityTimeFactor: 1,
		FacilityCostFactor: 1,
	}
	b.nodes++
	if b.nodes > nodeCap {
		b.tooLarge = true
		return node, nil
	}

	if !isRoot {
		if have := b.stock[typeID]; have > 0 {
			if have > requiredQty {
				have = requiredQty
			}
			node.Have = have
			b.stock[typeID] -= have
		}
	}
	node.Shortfall = requiredQty - node.Have

	if bp == nil {
		resolved, ok := b.src.BlueprintForProduct(typeID)
		if !ok {
			bp = nil
		} else {
			bp = resolved
		}
	}

	// Leaf outcomes: no blueprint, fully covered by stock, a
	// cycle back to an ancestor, or the depth safety cap. A leaf
	// prices its shortfall at the market guide. Leaves run no
	// job and research nothing: zeros, known.
	leaf := func() *Node {
		node.JobKnown, node.ResearchKnown = true, true
		if p, ok := UnitPrice(b.prices, typeID); ok {
			node.UnitPrice = p
			node.PriceKnown = true
			node.LineCost = p * float64(node.Shortfall)
			node.BuyCost = node.LineCost
			// Leaves can't be built; BvB not applicable.
			// The blueprint guard: if this leaf IS a
			// blueprint type, market prices are BPO not BPC, BvB
			// would be meaningless, so mark inapplicable.
			node.BvBApplicable = false
		} else {
			node.CostComplete = false
		}
		return node
	}
	switch {
	case node.Shortfall <= 0:
		node.CostComplete = true
		node.JobKnown, node.ResearchKnown = true, true
		return node, nil
	case bp == nil:
		return leaf(), nil
	case path[typeID]:
		node.Cycle = true
		return leaf(), nil
	case depth >= maxDepth:
		node.DepthCapped = true
		return leaf(), nil
	}

	// Build node.
	node.Blueprint = bp
	perRun := QuantityPerRun(bp)
	node.Runs = (node.Shortfall + perRun - 1) / perRun
	node.ProducedQty = node.Runs * perRun
	node.SurplusQty = node.ProducedQty - node.Shortfall

	// Resolve this node's own facility factors. Exact fits are strictly
	// product-specific: a missing or unsupported product fails the plan
	// instead of inheriting the root's factors or legacy tiers. Legacy
	// scalar factors remain the fallback only when no exact resolver is
	// configured.
	matFactor, timeFactor, costFactor := b.matFactor, b.timeFactor, b.costFactor
	if bp.Reaction {
		matFactor, timeFactor, costFactor = b.reaction.MatFactor, b.reaction.TimeFactor, b.reaction.CostFactor
		if b.exactRx != nil {
			factors, err := resolveExactFactors(b.exactRx, "reaction", typeID)
			if err != nil {
				return nil, err
			}
			matFactor, timeFactor, costFactor = factors.Material, factors.Time, factors.Cost
		}
	} else if b.exactMfg != nil {
		factors, err := resolveExactFactors(b.exactMfg, "manufacturing", typeID)
		if err != nil {
			return nil, err
		}
		matFactor, timeFactor, costFactor = factors.Material, factors.Time, factors.Cost
	}
	node.FacilityMatFactor, node.FacilityTimeFactor, node.FacilityCostFactor = matFactor, timeFactor, costFactor

	if bp.Reaction {
		node.MESource = "reaction"
		node.TimeSeconds = reactionplan.Seconds(bp.TimeSeconds, node.Runs, timeFactor)
	} else {
		node.ME, node.TE, node.MESource = b.resolveME(bp)
		node.TimeSeconds = JobSeconds(bp.TimeSeconds, node.Runs, node.TE)
		if timeFactor != 1 && node.TimeSeconds > 0 {
			node.TimeSeconds = max(int64(math.Round(float64(node.TimeSeconds)*timeFactor)), 1)
		}
	}
	// need is a material's units for this node's runs: the build
	// structure's rounding, or a refinery's per-job reaction rounding.
	need := func(base int64, me int) int64 {
		if bp.Reaction {
			return reactionplan.Quantity(base, node.Runs, matFactor)
		}
		return MaterialForRunsFactored(base, node.Runs, me, matFactor)
	}

	if path == nil {
		path = make(map[int64]bool)
	}
	path[typeID] = true
	defer delete(path, typeID)

	mats := append([]Material(nil), bp.Materials...)
	sort.Slice(mats, func(i, j int) bool { return mats[i].TypeID < mats[j].TypeID })
	for _, m := range mats {
		child, err := b.expand(m.TypeID, nil, depth+1, m.Quantity, need(m.Quantity, node.ME), false, path)
		if err != nil {
			return nil, err
		}
		node.Children = append(node.Children, child)
		node.LineCost += child.LineCost
		if !child.CostComplete {
			node.CostComplete = false
		}
		if b.tooLarge {
			break
		}
	}
	// Installation fee and research saving, both over the direct
	// materials at this node's runs. The fee is charged on the
	// estimated item value: the blueprint's base quantities (ME0,
	// no facility bonus) at adjusted price, never the reduced
	// quantities the job consumes (see JobFee). The saving
	// reprices the consumed materials at ME10 through each
	// child's effective unit cost. Either stays unknown while any
	// input it needs is unknown. Children align with mats unless
	// the node cap cut the loop short.
	costIndex := b.costIndex
	if bp.Reaction {
		costIndex = b.reaction.CostIndex
	}
	node.JobKnown, node.ResearchKnown = costIndex > 0, true
	var eiv float64
	for i, child := range node.Children {
		if i >= len(mats) {
			break
		}
		qty := need(mats[i].Quantity, node.ME)
		if adj, ok := b.adjusted[mats[i].TypeID]; ok {
			eiv += float64(mats[i].Quantity) * float64(node.Runs) * adj
		} else {
			node.JobKnown = false
		}
		if bp.Reaction {
			continue // a formula cannot be researched: no saving
		}
		if !child.CostComplete || child.RequiredQty <= 0 {
			node.ResearchKnown = false
			continue
		}
		unit := child.LineCost / float64(child.RequiredQty)
		// Both sides of the comparison are what this facility
		// would consume: the quantity at the blueprint's ME and
		// at ME10, each under the same structure and rig bonus.
		// (Comparing a rigged quantity with an unrigged ME10 one
		// made a fully researched blueprint in a rigged
		// structure show a negative saving.) Research never
		// costs materials, so a line cannot save less than zero.
		if spare := qty - MaterialForRunsFactored(mats[i].Quantity, node.Runs, 10, matFactor); spare > 0 {
			node.ResearchSaving += float64(spare) * unit
		}
	}
	if node.JobKnown {
		if bp.Reaction {
			node.JobCost = JobFee(eiv, costIndex, costFactor, b.reaction.Tax, false)
		} else {
			node.JobCost = JobFee(eiv, costIndex, costFactor, b.facilityTax, b.alphaClone)
		}
	}
	// Per-node buy-vs-build. BuildCost is the optimal cost to build this
	// node: each child's cheaper choice (buy vs optimal build) plus this
	// node's installation fee (JobCost). Delta positive = building saves money.
	var optChildren float64
	for _, child := range node.Children {
		if child.Blueprint != nil && child.BvBApplicable && child.BvBDelta < 0 && child.PriceKnown {
			optChildren += child.BuyCost
		} else if child.Blueprint != nil {
			optChildren += child.BuildCost
		} else {
			optChildren += child.LineCost
		}
	}
	node.BuildCost = optChildren + node.JobCost
	if p, ok := UnitPrice(b.prices, typeID); ok {
		node.UnitPrice = p
		node.PriceKnown = true
		node.BuyCost = p * float64(node.Shortfall)
		node.BvBDelta = node.BuyCost - node.BuildCost
		// The blueprint guard: blueprint-type products are excluded
		// from BvB (ESI lists BPO prices, not BPC contract prices).
		// A product with a blueprint is not itself a blueprint, so
		// BvB applies here; the guard matters for leaf materials
		// that ARE blueprint types (handled in leaf()).
		node.BvBApplicable = true
	}
	return node, nil
}

// resolveExactFactors validates one exact resolver result. A resolver
// error or invalid multiplier is returned wrapped in
// ErrExactFactorsUnavailable; neither legacy scalar factors nor a
// neutral 1 is substituted.
func resolveExactFactors(resolve ExactFactorResolver, activity string, productTypeID int64) (FacilityFactors, error) {
	factors, err := resolve(productTypeID)
	if err != nil {
		return FacilityFactors{}, fmt.Errorf("%w: %s product %d: %v", ErrExactFactorsUnavailable, activity, productTypeID, err)
	}
	valid := func(v float64) bool { return v > 0 && !math.IsNaN(v) && !math.IsInf(v, 0) }
	if productTypeID <= 0 || !valid(factors.Material) || !valid(factors.Time) || !valid(factors.Cost) {
		return FacilityFactors{}, fmt.Errorf("%w: invalid %s factors for product %d", ErrExactFactorsUnavailable, activity, productTypeID)
	}
	return factors, nil
}
