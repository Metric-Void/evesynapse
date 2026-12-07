package buildplanner

// Planner payload: one JSON blob per computed plan carrying the
// full build tree with every figure the client may display.
// plan.js mirrors the preset rollup, the schedule and the header
// lines here so a make/buy toggle recomputes live; each mirrored
// function names its twin in plan.js, and a change to either side
// must change both. Each preset's totals ride along; the client
// compares in integer cents and falls back to the server figures
// on any mismatch, so a drifted mirror shows server truth, never an
// invented number.

import (
	"context"
	json "github.com/goccy/go-json"
	"html/template"
	"maps"
	"math"
	"net/url"
	"sort"
	"strconv"
	"strings"
	"time"

	"evesynapse/internal/buildplan"
	db "evesynapse/internal/db/sqlc"
	"evesynapse/internal/esi"
	"evesynapse/internal/fitview"
	"evesynapse/internal/humanize"
	"evesynapse/internal/logging"
	"evesynapse/internal/piplan"
	"evesynapse/internal/reactionplan"
)

const (
	// plannerForgeRegionID is The Forge: the Jita sell source.
	plannerForgeRegionID = 10000002
	// plannerDefaultSystemID is Jita: the default build system
	// for the cost-index lookup (the operator overrides it).
	plannerDefaultSystemID = 30000142
	// plannerCostActivity is the ESI industry cost-index
	// activity for manufacturing (the activity names in
	// industry_cost_indices are ESI's, not SDE IDs).
	plannerCostActivity = "manufacturing"
	// plannerMarketJita prices from Forge sell rows;
	// plannerMarketGuide is the default resolved house map.
	plannerMarketJita  = "jita"
	plannerMarketGuide = "guide"
)

// planCents rounds ISK to integer cents: the unit every payload
// money field uses, so client and server compare exactly.
func planCents(f float64) int64 {
	return int64(math.Round(f * 100))
}

// walkSellCents (mirrored by plan.js walkSellCents: change both)
// prices qty units by buying them from levels, lowest sell first,
// in integer cents. Units past the last level are priced at the
// highest sell walked, the rule the appraisal's cost to buy uses.
// ok is false when there is nothing to walk.
func walkSellCents(levels [][2]int64, qty int64) (cost int64, ok bool) {
	if qty <= 0 || len(levels) == 0 {
		return 0, false
	}
	var last int64
	rem := qty
	for _, l := range levels {
		if rem <= 0 {
			break
		}
		take := min(rem, l[1])
		cost += take * l[0]
		last = l[0]
		rem -= take
	}
	return cost + rem*last, true
}

// planSellDepth reads the sell orders the shopping lines walk: for
// every type below the product, regionID's sell side lowest first in
// integer cents, cut once it covers the most the tree could buy of
// that type under any mask (the sum of its nodes' shortfalls). One
// bounded read; a type with nothing on sale is absent and its lines
// fall back to the unit price.
func (app *planner) planSellDepth(ctx context.Context, root *buildplan.Node, regionID int64) map[int64][][2]int64 {
	most := map[int64]int64{}
	var visit func(n *buildplan.Node)
	visit = func(n *buildplan.Node) {
		for _, c := range n.Children {
			if c.Shortfall > 0 {
				most[c.TypeID] += c.Shortfall
			}
			visit(c)
		}
	}
	visit(root)
	if len(most) == 0 {
		return nil
	}
	ids := make([]int64, 0, len(most))
	for id := range most {
		ids = append(ids, id)
	}
	sort.Slice(ids, func(i, j int) bool { return ids[i] < ids[j] })
	books, err := app.deps.SellOrderDepth(ctx, regionID, ids)
	if err != nil {
		logging.Errorf("planner: sell order depth: %v", err)
		return nil
	}
	out := make(map[int64][][2]int64, len(books))
	for id, levels := range books {
		need := most[id]
		var rows [][2]int64
		for _, l := range levels {
			if need <= 0 {
				break
			}
			if c := planCents(l.Price); c > 0 && l.Volume > 0 {
				rows = append(rows, [2]int64{c, l.Volume})
				need -= l.Volume
			}
		}
		if len(rows) > 0 {
			out[id] = rows
		}
	}
	return out
}

// planNodeDTO is one engine node, JSON-ready. Money is integer
// cents, durations whole seconds; Kids nest the subtree.
type planNodeDTO struct {
	ID        int64  `json:"id"`
	Name      string `json:"name"`
	URL       string `json:"url"`
	Depth     int    `json:"depth"`
	Build     bool   `json:"build"`
	Need      int64  `json:"need"`
	Have      int64  `json:"have"`
	Short     int64  `json:"short"`
	Runs      int64  `json:"runs"`
	Produced  int64  `json:"produced"`
	Surplus   int64  `json:"surplus"`
	ME        int    `json:"me"`
	TE        int    `json:"te"`
	MESource  string `json:"meSrc"`
	TimeSec   int64  `json:"timeSec"`
	Materials int64  `json:"materials"`
	Complete  bool   `json:"complete"`
	Unit      int64  `json:"unit"`
	Known     bool   `json:"known"`
	Buy       int64  `json:"buy"`
	Job       int64  `json:"job"`
	JobKnown  bool   `json:"jobKnown"`
	Save      int64  `json:"save"`
	SaveKnown bool   `json:"saveKnown"`
	// BuildCost is building this node's shortfall: its materials and
	// its job fee, in cents (the card's build figure).
	BuildCost  int64  `json:"buildCost"`
	Delta      int64  `json:"delta"`
	DeltaOn    bool   `json:"deltaOn"`
	Cycle      bool   `json:"cycle"`
	Capped     bool   `json:"capped"`
	Origin     string `json:"origin,omitempty"`
	OriginTier string `json:"originTier,omitempty"`
	// Reaction: a reaction formula made in the plan's refinery (the
	// card's chip reads REACT).
	Reaction bool           `json:"reaction,omitempty"`
	Kids     []*planNodeDTO `json:"kids,omitempty"`
}

// planOriginClassifier classifies where a node comes from, for
// the origin line on its card: PI commodities by name (the same
// table the PI planner plans from, tier included), reaction
// products by their SDE group. Anything else is unclassified.
func planOriginClassifier(groups map[int64]string) func(int64, string) (string, string) {
	return func(id int64, name string) (string, string) {
		if tier := piplan.TierOf(name); tier != "" {
			return "pi", string(tier)
		}
		if reactionplan.CategoryOfGroup(groups[id]) != "" {
			return "reaction", ""
		}
		return "", ""
	}
}

// planNodeToDTO converts one engine node. factor scales job
// time (trained skills, manual override); money rounds to cents.
// nodeTimeFactor is the skill factor a node's job time takes: the
// manufacturing skills' factor, or 1 for a reaction, whose time
// already carries the refinery and the Reactions skill.
func nodeTimeFactor(n *buildplan.Node, factor float64) float64 {
	if n.Blueprint != nil && n.Blueprint.Reaction {
		return 1
	}
	return factor
}

func planNodeToDTO(n *buildplan.Node, nameOf func(int64) string, factor float64, originOf func(int64, string) (string, string)) *planNodeDTO {
	d := &planNodeDTO{
		ID: n.TypeID, Name: nameOf(n.TypeID),
		URL:   "/items/type/" + strconv.FormatInt(n.TypeID, 10) + "/",
		Depth: n.Depth, Build: n.Blueprint != nil,
		Need: n.RequiredQty, Have: n.Have, Short: n.Shortfall,
		Runs: n.Runs, Produced: n.ProducedQty, Surplus: n.SurplusQty,
		ME: n.ME, TE: n.TE, MESource: n.MESource,
		TimeSec:   int64(math.Round(float64(n.TimeSeconds) * nodeTimeFactor(n, factor))),
		Materials: planCents(n.LineCost), Complete: n.CostComplete,
		Unit: planCents(n.UnitPrice), Known: n.PriceKnown,
		Buy: planCents(n.BuyCost),
		Job: planCents(n.JobCost), JobKnown: n.JobKnown,
		BuildCost: planCents(n.LineCost) + planCents(n.JobCost),
		Save:      planCents(n.ResearchSaving), SaveKnown: n.ResearchKnown,
		Delta: planCents(n.BvBDelta), DeltaOn: n.BvBApplicable,
		Cycle: n.Cycle, Capped: n.DepthCapped,
	}
	if originOf != nil && n.Blueprint == nil {
		d.Origin, d.OriginTier = originOf(n.TypeID, d.Name)
	}
	d.Reaction = n.Blueprint != nil && n.Blueprint.Reaction
	for _, c := range n.Children {
		d.Kids = append(d.Kids, planNodeToDTO(c, nameOf, factor, originOf))
	}
	return d
}

// planPreset is one scenario mask over the tree: full builds
// every buildable node, optimized builds where building saves
// (or ties) and buys the rest, buyComponents builds only the
// root. The client mirrors these masks exactly; the server's
// totals are the canonical cross-check.
type planPreset int

const (
	planPresetFull planPreset = iota
	planPresetOptimized
	planPresetBuyComponents
)

// planShopLine is one aggregated buy line under a preset.
// UnitLine/CostLine are display strings ("no price data" when
// unknown) so the static list needs no client math.
type planShopLine struct {
	TypeID   int64  `json:"id"`
	Name     string `json:"name"`
	Qty      int64  `json:"qty"`
	Unit     int64  `json:"unit"`
	Cost     int64  `json:"cost"`
	Known    bool   `json:"known"`
	UnitLine string `json:"unitLine"`
	CostLine string `json:"costLine"`
}

// planJobSpan is one scheduled build job for the Gantt view:
// server-computed start/end/slot/critical, rendered as-is.
type planJobSpan struct {
	TypeID   int64  `json:"id"`
	Name     string `json:"name"`
	Start    int64  `json:"start"`
	End      int64  `json:"end"`
	Slot     int    `json:"slot"`
	Critical bool   `json:"critical"`
	// Reaction: the job runs on a reaction slot (Slot counts on from
	// the manufacturing slots).
	Reaction bool `json:"reaction,omitempty"`
}

// planPresetTotals is the canonical economics of one preset.
// Money is integer cents; ElapsedSeconds is the slot-aware
// schedule makespan. Incomplete counts nodes whose shortfall
// has no price; FeesKnown is false while any built job's fee
// is unknown.
type planPresetTotals struct {
	Materials int64 `json:"materials"`
	Fees      int64 `json:"fees"`
	FeesKnown bool  `json:"feesKnown"`
	Landed    int64 `json:"landed"`
	// Bought is the at-market cost of purchased lines; Built
	// the market cost of raw materials consumed by built jobs.
	// Bought + Built always equals Materials.
	Bought int64 `json:"bought"`
	Built  int64 `json:"built"`
	// RootBought: this scenario buys the finished product
	// outright and builds nothing.
	RootBought bool    `json:"rootBought"`
	Complete   bool    `json:"complete"`
	Unpriced   int     `json:"unpriced"`
	Value      int64   `json:"value"`
	Known      bool    `json:"valueKnown"`
	Profit     int64   `json:"profit"`
	ProfKnown  bool    `json:"profKnown"`
	MarginPct  float64 `json:"marginPct"`
	Elapsed    int64   `json:"elapsed"`
	// PerHour is the profit per hour of critical path, in cents,
	// when profit and elapsed time are both known.
	PerHour  int64 `json:"perHour"`
	BuyValue int64 `json:"buyValue"`
	// The hub split: the bought value against the stock on hand, as
	// whole percents for the words and one decimal for the bar.
	SplitKnown    bool           `json:"splitKnown"`
	BuyPct        float64        `json:"buyPct"`
	BuyPctRound   int64          `json:"buyPctRound"`
	StockPctRound int64          `json:"stockPctRound"`
	StockVal      int64          `json:"stockVal"`
	Shopping      []planShopLine `json:"shopping"`
	Jobs          []planJobSpan  `json:"jobs"`
}

// planRollup accumulates one preset's totals over the tree, with
// the reader's per-node build/buy overrides (path -> buy) on top.
// The server is the one compute path (Nate 2026-12-02): plan.js
// only renders what this returns. Bought subtrees are pruned
// (their jobs, fees and shopping never accrue); covered nodes cost
// nothing. Node paths are the DTO's: root "0", kids "0.0", "0.1"...
type planRollup struct {
	preset     planPreset
	overrides  map[string]bool
	factor     float64
	tot        planPresetTotals
	shop       map[int64]int64
	shopBought map[int64]int64
	jobs       []*planSchedNode
}

type planSchedNode struct {
	n    *buildplan.Node
	dur  int64
	deps []*planSchedNode
}

func (r *planRollup) buyNode(n *buildplan.Node, path string, isRoot bool) bool {
	if n.Blueprint == nil {
		return true // leaves only ever buy
	}
	if buy, ok := r.overrides[path]; ok {
		return buy
	}
	switch r.preset {
	case planPresetBuyComponents:
		return !isRoot
	case planPresetOptimized:
		return n.BvBApplicable && n.BvBDelta < 0 && n.PriceKnown
	default:
		return false
	}
}

func (r *planRollup) addLeaf(n *buildplan.Node, built bool) {
	if n.Shortfall <= 0 {
		return
	}
	r.shop[n.TypeID] += n.Shortfall
	if !built {
		r.shopBought[n.TypeID] += n.Shortfall
	}
	if n.PriceKnown {
		c := planCents(n.LineCost)
		r.tot.Materials += c
		r.tot.BuyValue += c
		if built {
			r.tot.Built += c
		} else {
			r.tot.Bought += c
		}
	} else {
		r.tot.Complete = false
		r.tot.Unpriced++
	}
}

func (r *planRollup) add(n *buildplan.Node, path string, isRoot, built bool) *planSchedNode {
	if n.Shortfall <= 0 {
		return nil // covered by stock: no cost, no time
	}
	if n.Blueprint == nil {
		r.addLeaf(n, built)
		return nil
	}
	if r.buyNode(n, path, isRoot) {
		// The finished product is never a shopping line: when
		// a scenario buys the root outright, its cost still
		// accrues below, but the buy verdict lives in the
		// header, not in the list of inputs to buy.
		if isRoot {
			r.tot.RootBought = true
		} else {
			r.shop[n.TypeID] += n.Shortfall
			r.shopBought[n.TypeID] += n.Shortfall
		}
		if n.PriceKnown {
			c := planCents(n.BuyCost)
			r.tot.Materials += c
			r.tot.BuyValue += c
			r.tot.Bought += c
		} else {
			r.tot.Complete = false
			r.tot.Unpriced++
		}
		return nil // bought: the subtree is pruned
	}
	sn := &planSchedNode{n: n, dur: int64(math.Round(float64(n.TimeSeconds) * nodeTimeFactor(n, r.factor)))}
	if n.JobKnown {
		r.tot.Fees += planCents(n.JobCost)
	} else {
		r.tot.FeesKnown = false
	}
	for i, c := range n.Children {
		if dep := r.add(c, path+"."+strconv.Itoa(i), false, true); dep != nil {
			sn.deps = append(sn.deps, dep)
		}
	}
	r.jobs = append(r.jobs, sn)
	return sn
}

// planSchedule (mirrored by plan.js schedule: change both) runs
// deterministic list scheduling over the
// preset's jobs: post-order (children first), ties by type ID,
// each job on the lowest free slot once its dependencies end.
// It returns spans and the makespan.
// planSlotCount is the job slots a plan schedules on: manufacturing
// (and science) slots, and reaction slots.
type planSlotCount struct {
	Mfg int
	Rx  int
}

func planSchedule(jobs []*planSchedNode, slots planSlotCount, nameOf func(int64) string) ([]planJobSpan, int64) {
	mfg, rx := max(1, slots.Mfg), max(1, slots.Rx)
	ordered := append([]*planSchedNode(nil), jobs...)
	sort.Slice(ordered, func(i, j int) bool {
		if ordered[i].n.Depth != ordered[j].n.Depth {
			return ordered[i].n.Depth > ordered[j].n.Depth
		}
		return ordered[i].n.TypeID < ordered[j].n.TypeID
	})
	// Two queues: reaction jobs take reaction slots, every other job
	// a manufacturing slot. Reaction slots number on from the
	// manufacturing ones.
	free := make([]int64, mfg)
	rfree := make([]int64, rx)
	end := make(map[*planSchedNode]int64, len(ordered))
	at := make(map[*planSchedNode]int, len(ordered))
	spans := make([]planJobSpan, 0, len(ordered))
	var makespan int64
	for _, sn := range ordered {
		var ready int64
		for _, d := range sn.deps {
			if end[d] > ready {
				ready = end[d]
			}
		}
		reaction := sn.n.Blueprint != nil && sn.n.Blueprint.Reaction
		pool, base := free, 0
		if reaction {
			pool, base = rfree, mfg
		}
		slot := 0
		for s := 1; s < len(pool); s++ {
			if pool[s] < pool[slot] {
				slot = s
			}
		}
		start := max(pool[slot], ready)
		finish := start + sn.dur
		pool[slot] = finish
		end[sn] = finish
		if finish > makespan {
			makespan = finish
		}
		at[sn] = len(spans)
		spans = append(spans, planJobSpan{
			TypeID: sn.n.TypeID, Name: nameOf(sn.n.TypeID),
			Start: start, End: finish, Slot: base + slot, Reaction: reaction,
		})
	}
	// Critical path: longest duration chain ending at the root
	// job, walked back through built dependencies.
	longest := make(map[*planSchedNode]int64, len(ordered))
	var chain func(sn *planSchedNode) int64
	chain = func(sn *planSchedNode) int64 {
		if v, ok := longest[sn]; ok {
			return v
		}
		best := int64(0)
		for _, d := range sn.deps {
			if v := chain(d); v > best {
				best = v
			}
		}
		longest[sn] = sn.dur + best
		return longest[sn]
	}
	if len(ordered) > 0 {
		var root *planSchedNode
		for _, sn := range ordered {
			if sn.n.Depth == 0 {
				root = sn
				break
			}
		}
		if root == nil {
			root = ordered[0]
		}
		chain(root)
		for cur := root; cur != nil; {
			spans[at[cur]].Critical = true
			var next *planSchedNode
			var best int64 = -1
			for _, d := range cur.deps {
				if longest[d] > best {
					best, next = longest[d], d
				}
			}
			cur = next
		}
	}
	sort.Slice(spans, func(i, j int) bool {
		if spans[i].Start != spans[j].Start {
			return spans[i].Start < spans[j].Start
		}
		return spans[i].Slot < spans[j].Slot
	})
	return spans, makespan
}

// planPayload is the whole client blob: the tree with every
// figure, the three canonical preset totals (the cross-check),
// and the run's inputs. Money is integer cents throughout.
type planPayload struct {
	Product    int64   `json:"product"`
	Name       string  `json:"name"`
	Produced   int64   `json:"produced"`
	Market     string  `json:"market"`
	MarketName string  `json:"marketName"`
	SystemID   int64   `json:"system"`
	SystemName string  `json:"systemName"`
	IndexPct   float64 `json:"indexPct"`
	IndexKnown bool    `json:"indexKnown"`
	PricesNote string  `json:"pricesNote"`
	Slots      int     `json:"slots"`
	SlotsNote  string  `json:"slotsNote"`
	// RxSlots and RxSlotsNote: the reaction slots reaction jobs
	// queue on, beside the manufacturing Slots.
	RxSlots      int    `json:"rxSlots"`
	RxSlotsNote  string `json:"rxSlotsNote"`
	RxEnabled    bool   `json:"rxEnabled,omitempty"`
	RxFacility   string `json:"rxFac,omitempty"`
	RxSlotsFree  int    `json:"rxSlotsFree,omitempty"`
	RxSlotsTotal int    `json:"rxSlotsTotal,omitempty"`
	RxSlotsKnown bool   `json:"rxSlotsKnown,omitempty"`
	TimeNote     string `json:"timeNote"`
	// Owner is the one character the jobs are timed and slotted
	// as (planOwner); OwnerNote is set when the plan spans more
	// characters than that.
	Owner     string           `json:"owner"`
	OwnerNote string           `json:"ownerNote"`
	Root      *planNodeDTO     `json:"root"`
	Full      planPresetTotals `json:"full"`
	Optimized planPresetTotals `json:"optimized"`
	BuyComp   planPresetTotals `json:"buyComp"`
	// Custom is the reader's own mask (a preset plus per-node build or
	// buy overrides, ?pmask=&ov=), computed here so plan.js only
	// renders; absent without overrides.
	Custom *planPresetTotals `json:"custom,omitempty"`
	// StockVal is the priced stockpile behind the hub split.
	// It never depends on the mask, so it sits at top level.
	StockVal int64 `json:"stockVal"`
	// Depth is, per type the plan may buy, the market's sell orders
	// lowest first as [price in cents, units], cut once they cover
	// the most the tree could buy of it (planSellDepth). Shopping
	// lines walk it for their quantity (walkSellCents), here on the
	// server only.
	Depth map[int64][][2]int64 `json:"-"`
}

// planTimeSkills resolves the manufacturing time skills' type
// IDs from static data by name (IDs are CCP's to change).
func (app *planner) planTimeSkills(ctx context.Context) map[string]int64 {
	out := map[string]int64{"Industry": 0, "Advanced Industry": 0}
	rows, err := app.queries.ListSDETypesByNames(ctx, []string{"Industry", "Advanced Industry"})
	if err != nil {
		logging.Errorf("planner: time skill IDs: %v", err)
		return out
	}
	for _, r := range rows {
		if _, ok := out[r.Name]; ok {
			out[r.Name] = r.TypeID
		}
	}
	return out
}

// planOwner names the one character a plan's jobs are timed and
// slotted as. Job slots are per character in game, and so are the
// skills that shorten a job, so neither may be the best level
// found across several characters. The planner assigns no step to
// anyone in particular, so every step is the owner's.
//
// A single judged character owns its plan. A wider scope (a tag,
// everyone together) pools stock and blueprints, and is owned by
// the acting character when it is in the scope, else by the
// scope's first character.
func planOwner(chars []db.Character, actingID int64) *db.Character {
	for i := range chars {
		if chars[i].CharacterID == actingID {
			return &chars[i]
		}
	}
	if len(chars) > 0 {
		return &chars[0]
	}
	return nil
}

// planOwnerNote says so when a plan spans characters: whose skills
// time and slot the jobs, and that the stock and blueprints are
// pooled. A one-character plan needs no such line.
func planOwnerNote(owner *db.Character, chars []db.Character) string {
	if owner == nil || len(chars) < 2 {
		return ""
	}
	return "Jobs timed and slotted as " + owner.Name + "; stock and blueprints pooled from " + strconv.Itoa(len(chars)) + " characters"
}

// planTimeFactor is the job-time multiplier from the owner's
// trained Industry (4%/level) and Advanced Industry (3%/level),
// multiplicative after TE. Both levels are one character's (see
// planOwner). Unknown skills (or no owner) mean no reduction; a
// manual ?timef= value wins when sane.
func planTimeFactor(raw string, ids map[string]int64, data plannerScopeData, owner *db.Character) (float64, string) {
	if f, err := strconv.ParseFloat(raw, 64); err == nil && f >= 0.05 && f <= 1 {
		return f, "Manual time factor."
	}
	if owner == nil {
		return 1, "No time skills on file: full build times shown."
	}
	trained := data.Skills[owner.CharacterID]
	ind, adv := 0, 0
	if id := ids["Industry"]; id > 0 {
		ind = trained[id]
	}
	if id := ids["Advanced Industry"]; id > 0 {
		adv = trained[id]
	}
	if ind == 0 && adv == 0 {
		return 1, "No time skills on file for " + owner.Name + ": full build times shown."
	}
	factor := (1 - 0.04*float64(ind)) * (1 - 0.03*float64(adv))
	return factor, "Job times use " + owner.Name + "'s Industry and Advanced Industry."
}

// planSlots counts the owner's manufacturing job slots: one plus
// Mass Production plus Advanced Mass Production, both that one
// character's (see planOwner); a manual ?slots= value wins when
// sane.
func planSlots(raw string, ids map[string]int64, data plannerScopeData, owner *db.Character) (int, string) {
	if n, err := strconv.Atoi(raw); err == nil && n >= 1 && n <= 20 {
		return n, "Manual slot count."
	}
	if owner == nil {
		return 1, "One slot: no Mass Production on file."
	}
	trained := data.Skills[owner.CharacterID]
	slots := 1
	if id := ids["Mass Production"]; id > 0 {
		slots += trained[id]
	}
	if id := ids["Advanced Mass Production"]; id > 0 {
		slots += trained[id]
	}
	if slots <= 1 {
		return 1, "One slot: no Mass Production on file for " + owner.Name + "."
	}
	return slots, owner.Name + "'s job slots (Mass Production)."
}

// planFinishPreset (value, profit and margin mirrored by plan.js
// compute: change both) fills value/profit/shopping/schedule around
// a rollup: product sell value, margin, stock value, buy lines,
// and the slot-aware Gantt spans.
func planFinishPreset(r *planRollup, root *buildplan.Node, prices map[int64]esi.MarketPrice, depth map[int64][][2]int64, slots planSlotCount, nameOf func(int64) string, unitOf func(int64) (float64, bool)) {
	t := &r.tot
	ids := make([]int64, 0, len(r.shop))
	for id := range r.shop {
		ids = append(ids, id)
	}
	sort.Slice(ids, func(i, j int) bool { return nameOf(ids[i]) < nameOf(ids[j]) })
	var shopMaterials, shopBoughtCost, shopBuiltCost int64
	shopComplete := true
	for _, id := range ids {
		line := planShopLine{TypeID: id, Name: nameOf(id), Qty: r.shop[id]}
		if cost, ok := walkSellCents(depth[id], line.Qty); ok {
			// What buying the line's quantity costs now; the unit is
			// that cost over the quantity, rounded half up like
			// plan.js Math.round.
			line.Cost = cost
			line.Unit = (cost + line.Qty/2) / line.Qty
			line.Known = true
			line.UnitLine = iskCompactCents(line.Unit)
			line.CostLine = iskCompactCents(line.Cost)
		} else if p, ok := unitOf(id); ok {
			line.Unit = planCents(p)
			line.Cost = line.Unit * line.Qty
			line.Known = true
			line.UnitLine = iskCompactCents(line.Unit)
			line.CostLine = iskCompactCents(line.Cost)
		} else {
			line.UnitLine = "no price data"
			shopComplete = false
		}
		shopMaterials += line.Cost
		bq := r.shopBought[id]
		switch {
		case bq >= line.Qty:
			shopBoughtCost += line.Cost
		case bq <= 0:
			shopBuiltCost += line.Cost
		default:
			bc := int64(math.Round(float64(line.Cost) * float64(bq) / float64(line.Qty)))
			shopBoughtCost += bc
			shopBuiltCost += line.Cost - bc
		}
		t.Shopping = append(t.Shopping, line)
	}
	// Strict parity: Cost Summary materials total MUST equal the Buy List
	// WalkBook total so both panels always agree to the exact cent, and
	// Bought + Built strictly sums to Materials.
	if len(t.Shopping) > 0 {
		t.Materials = shopMaterials
		t.BuyValue = shopMaterials
		t.Bought = shopBoughtCost
		t.Built = shopBuiltCost
		t.Complete = shopComplete
	}
	t.Landed = t.Materials + t.Fees
	// Unit first, then multiply: the client sees the same
	// rounded unit, so both sides round identically.
	if p, ok := buildplan.UnitPrice(prices, root.TypeID); ok {
		unit := planCents(p)
		t.Value = unit * root.ProducedQty
		t.Known = true
		if t.Complete && t.FeesKnown && t.Value > 0 {
			t.Profit = t.Value - t.Landed
			t.ProfKnown = true
			t.MarginPct = float64(t.Profit) / float64(t.Value) * 100
		}
	}
	t.Jobs, t.Elapsed = planSchedule(r.jobs, slots, nameOf)
	if t.ProfKnown && t.Elapsed > 0 {
		t.PerHour = int64(math.Round(float64(t.Profit) / (float64(t.Elapsed) / 3600)))
	}
	// An empty preset (the mask buys the finished product, or
	// stock covers everything) must still marshal as [], never
	// null: the client dereferences both lists on first load.
	if t.Shopping == nil {
		t.Shopping = []planShopLine{}
	}
	if t.Jobs == nil {
		t.Jobs = []planJobSpan{}
	}
}

// iskCompactCents formats integer cents compactly for dense
// dashboards: 81.42B, 3.10M, 250.00, always with ISK. The
// client mirrors this exactly (plan.js iskC), so keep the two
// in step.
func iskCompactCents(c int64) string {
	neg := c < 0
	if neg {
		c = -c
	}
	f := float64(c) / 100
	var s string
	switch {
	case f >= 1e9:
		s = strconv.FormatFloat(f/1e9, 'f', 2, 64) + "\u00a0B"
	case f >= 1e6:
		s = strconv.FormatFloat(f/1e6, 'f', 2, 64) + "\u00a0M"
	case f >= 1e3:
		s = strconv.FormatFloat(f/1e3, 'f', 2, 64) + "\u00a0K"
	default:
		s = strconv.FormatFloat(f, 'f', 2, 64)
	}
	if neg {
		s = "-" + s
	}
	return s + " ISK"
}

// planHeaderLines (mirrored by plan.js renderHeader: change both)
// formats the optimized preset for the header
// stat blocks: landed cost, market value, margin, elapsed.
// Unknowns stay visible as unknowns, never zeros.
func planHeaderLines(p *planPayload) (landed, landedSub, value, margin, marginSub, elapsed, elapsedSub string) {
	b := p.Optimized
	landedSub = "materials"
	if b.FeesKnown && b.Fees > 0 {
		landedSub = "materials + fees"
	} else if !b.FeesKnown {
		landedSub = "materials (fees unknown)"
	}
	if b.Complete {
		landed = iskCompactCents(b.Landed)
	} else {
		landed = "partial"
		landedSub += " · some prices missing"
	}
	if b.Known {
		value = iskCompactCents(b.Value)
	} else {
		value = "—"
	}
	if b.ProfKnown {
		margin = iskCompactCents(b.Profit)
		if b.Profit > 0 {
			margin = "+" + margin
		}
		sub := ""
		if b.Value > 0 {
			sub = strconv.FormatFloat(b.MarginPct, 'f', 1, 64) + "% of market value"
		}
		if b.Elapsed > 0 {
			perHour := float64(b.Profit) / 100 / (float64(b.Elapsed) / 3600)
			if sub != "" {
				sub += " · "
			}
			sub += iskCompactCents(planCents(perHour)) + "/hour"
		}
		marginSub = sub
	} else {
		margin = "—"
		marginSub = "needs full prices"
	}
	elapsed = humanize.Duration(time.Duration(b.Elapsed) * time.Second)
	elapsedSub = "critical path · " + strconv.Itoa(p.Slots) + " slot"
	if p.Slots != 1 {
		elapsedSub += "s"
	}
	return landed, landedSub, value, margin, marginSub, elapsed, elapsedSub
}

// planVerdictBuy is the verdict when the optimized plan buys the
// product: the optimized preset only does that when the market
// price is below the cost of building. plan.js carries the same
// words.
const planVerdictBuy = "Buy it on the market: building costs more"

// planVerdictLine is the build-vs-buy verdict shown above the
// preset buttons: the optimized scenario's profit, worded as
// what building (or buying) saves, with the color class of the
// winning side. The price itself already sits in the header, so
// the line carries only the saving. A scenario that buys the
// finished product has no saving to state (its cost is the
// market price, a margin of exactly zero): the line says to buy.
// plan.js renderHeader rewords it per preset with the same rule.
func planVerdictLine(p *planPayload) (text, cls string) {
	b := p.Optimized
	if b.RootBought {
		return planVerdictBuy, "buy"
	}
	if !b.Known || !b.ProfKnown {
		return "", ""
	}
	if b.Profit >= 0 {
		return "Building saves " + iskCompactCents(b.Profit), "build"
	}
	return "Buying saves " + iskCompactCents(-b.Profit), "buy"
}

// planStockValue prices the aggregate stockpile for the hub
// split: bought value comes from the preset, stock here.
func planStockValue(stock map[int64]int64, unitOf func(int64) (float64, bool)) int64 {
	var total int64
	for id, qty := range stock {
		if p, ok := unitOf(id); ok {
			total += planCents(p * float64(qty))
		}
	}
	return total
}

// planTotalsFor rolls one preset (with overrides, path -> buy, on top)
// up into its canonical totals: the one compute path every view reads.
func planTotalsFor(root *buildplan.Node, preset planPreset, overrides map[string]bool, prices map[int64]esi.MarketPrice, depth map[int64][][2]int64, unitOf func(int64) (float64, bool), factor float64, slots planSlotCount, stock map[int64]int64, nameOf func(int64) string) planPresetTotals {
	r := &planRollup{preset: preset, overrides: overrides, factor: factor, shop: make(map[int64]int64), shopBought: make(map[int64]int64)}
	r.tot.Complete = true
	r.tot.FeesKnown = true
	r.add(root, "0", true, false)
	planFinishPreset(r, root, prices, depth, slots, nameOf, unitOf)
	r.tot.StockVal = planStockValue(stock, unitOf)
	if tot := r.tot.BuyValue + r.tot.StockVal; tot > 0 {
		r.tot.SplitKnown = true
		share := float64(r.tot.BuyValue) / float64(tot)
		r.tot.BuyPct = math.Round(share*1000) / 10
		r.tot.BuyPctRound = int64(math.Round(share * 100))
		r.tot.StockPctRound = int64(math.Round((1 - share) * 100))
	}
	return r.tot
}

// planMaskFromQuery reads a reader's custom mask from the request: the
// preset it starts from (pmask) and the node overrides (ov, a comma list
// of "path:b" to buy or "path:m" to make). ok is false when no override
// is given or one is malformed.
func planMaskFromQuery(q url.Values) (planPreset, map[string]bool, bool) {
	raw := strings.TrimSpace(q.Get("ov"))
	if raw == "" {
		return 0, nil, false
	}
	preset := planPresetOptimized
	switch q.Get("pmask") {
	case "full":
		preset = planPresetFull
	case "buycomp":
		preset = planPresetBuyComponents
	}
	parts := strings.Split(raw, ",")
	if len(parts) > planMaxOverrides {
		return 0, nil, false
	}
	out := make(map[string]bool, len(parts))
	for _, part := range parts {
		path, verb, found := strings.Cut(part, ":")
		if !found || !planPathOK(path) || (verb != "b" && verb != "m") {
			return 0, nil, false
		}
		out[path] = verb == "b"
	}
	return preset, out, true
}

// planMaxOverrides bounds a custom mask's overrides.
const planMaxOverrides = 500

// planPathOK accepts a node path: "0", then dot-separated child indexes.
func planPathOK(path string) bool {
	if path != "0" && !strings.HasPrefix(path, "0.") {
		return false
	}
	if len(path) > 200 {
		return false
	}
	for _, seg := range strings.Split(path, ".")[1:] {
		if seg == "" {
			return false
		}
		if _, err := strconv.Atoi(seg); err != nil {
			return false
		}
	}
	return true
}

// buildPlanPayload computes the client blob around an expanded
// result: DTO tree, canonical preset totals with schedules,
// and the run's inputs. prices selects the market source; the
// unit function prices one type under it for shopping lines.
func buildPlanPayload(res *buildplan.Result, productID int64, prices map[int64]esi.MarketPrice, depth map[int64][][2]int64, unitOf func(int64) (float64, bool), factor float64, slots planSlotCount, stock map[int64]int64, nameOf func(int64) string, originOf func(int64, string) (string, string)) *planPayload {
	root := res.Root
	p := &planPayload{
		Product: productID, Name: nameOf(productID),
		Produced: root.ProducedQty,
		Root:     planNodeToDTO(root, nameOf, factor, originOf),
		Depth:    depth,
	}
	for _, preset := range []planPreset{planPresetFull, planPresetOptimized, planPresetBuyComponents} {
		tot := planTotalsFor(root, preset, nil, prices, depth, unitOf, factor, slots, stock, nameOf)
		switch preset {
		case planPresetFull:
			p.Full = tot
		case planPresetOptimized:
			p.Optimized = tot
		default:
			p.BuyComp = tot
		}
	}
	p.StockVal = p.Optimized.StockVal
	return p
}

// planRegionPricesModes reads canonical ItemPrices from the unified pricing store
// for the plan's closure types (bounded PK/RAM lookup), each side at the
// figure that answers it: inputs cost the hub's Ask (buying a typical order
// from the sellers; toggle input_mode=buy: the best buy order, bidding for
// them), the product lists at the hub's best sell order (toggle
// output_mode=buy: sells now for the Bid). An item with no real market takes
// its estimated value (the true value), as does a side with no order. Build-
// cost rows are skipped so a plan never grades building against its own build
// cost. Shopping lines then walk the hub's sell orders for their quantity.
func (app *planner) planRegionPricesModes(ctx context.Context, ids []int64, regionID, productID int64, inputBuy, outputBuy bool) (map[int64]esi.MarketPrice, time.Time, error) {
	itemPrices, err := app.deps.GetItemPrices(ctx, regionID, ids)
	if err != nil {
		return nil, time.Time{}, err
	}
	out := make(map[int64]esi.MarketPrice, len(itemPrices))
	var stamp time.Time
	for id, ip := range itemPrices {
		if ip.Source == "build_cost" {
			continue
		}
		// A picked region prices from its own book only: The Forge's
		// prices borrowed through the engine's hub fallback would read
		// as that region's (the payload says when it has none).
		if ip.Source == "hub_microstructure" && regionID != plannerForgeRegionID {
			continue
		}
		useBuy := inputBuy
		if id == productID {
			useBuy = outputBuy
		}
		var price float64
		switch {
		case ip.NoMarket:
			price = ip.Mark
		case id == productID && useBuy:
			price = ip.Bid
		case id == productID:
			price = ip.AskBest
		case useBuy:
			price = ip.BidBest
		default:
			price = ip.Ask
		}
		if price <= 0 {
			price = ip.Mark
		}
		if price > 0 {
			out[id] = esi.MarketPrice{TypeID: id, AveragePrice: price}
			if !ip.UpdatedAt.IsZero() && (stamp.IsZero() || ip.UpdatedAt.Before(stamp)) {
				stamp = ip.UpdatedAt
			}
		}
	}
	return out, stamp, nil
}

// planMarketRegion parses the ?market= selector: "" and
// "guide" are the cluster guide, "jita" is the legacy spelling
// of The Forge, and a bare region id prices from that region.
// Returns 0 for the guide.
func planMarketRegion(raw string) int64 {
	switch strings.TrimSpace(raw) {
	case "", plannerMarketGuide:
		return 0
	case plannerMarketJita:
		return plannerForgeRegionID
	}
	if n, err := strconv.ParseInt(strings.TrimSpace(raw), 10, 64); err == nil && n > 0 {
		return n
	}
	return 0
}

// resolvePlanPrices settles the planner's one price map from the
// house values (deps.HouseValues: the order appraisals, assets and
// fits use), per type. The build-cost tier never prices a plan, or a
// plan would grade building against the cost of building: such a type
// is left out of the map, unpriced, like a type no tier knows. CCP's
// guide prices play no part here; the guide still bases job fees, via
// planAdjustedMap, because CCP defines the fee base on it.
//
// Resolved prices ride in AveragePrice with AdjustedPrice left
// zero, so buildplan.UnitPrice reads exactly the resolved price
// and can never fall through to an adjusted figure.
func resolvePlanPrices(ids []int64, values map[int64]fitview.HouseValue) map[int64]esi.MarketPrice {
	out := make(map[int64]esi.MarketPrice, len(ids))
	for _, id := range ids {
		if v, ok := values[id]; ok && v.Unit > 0 && !v.Build {
			out[id] = esi.MarketPrice{TypeID: id, AveragePrice: v.Unit}
		}
	}
	return out
}

// planPriceMap resolves the plan's closure types via a bounded GetItemPrices
// lookup (no full-Forge scan, works identically in LOW_RAM_MODE=1).
func (app *planner) planPriceMap(ctx context.Context, ids []int64) map[int64]esi.MarketPrice {
	prices, _, err := app.planRegionPricesModes(ctx, ids, plannerForgeRegionID, 0, false, false)
	if err != nil {
		return resolvePlanPrices(ids, app.deps.HouseValues(ctx, ids))
	}
	return prices
}

// planMarket picks the price source for the blueprint closure using the
// unified pricing engine (supports ?input_mode=buy and ?output_mode=buy).
func (app *planner) planMarket(ctx context.Context, q url.Values, ids []int64, productID int64, base map[int64]esi.MarketPrice) (prices map[int64]esi.MarketPrice, market, marketName, pricesNote string) {
	regionID := planMarketRegion(q.Get("market"))
	market, marketName = plannerMarketGuide, "The Forge"
	if regionID == 0 {
		regionID = plannerForgeRegionID
	} else {
		market = strconv.FormatInt(regionID, 10)
		marketName = "Region " + market
		if name, ok := app.deps.MarketRegionName(ctx, regionID); ok {
			marketName = name
		} else if reg, err := app.queries.GetSDERegion(ctx, regionID); err == nil {
			marketName = reg.Name
		}
	}
	inputBuy := strings.EqualFold(strings.TrimSpace(q.Get("input_mode")), "buy")
	outputBuy := strings.EqualFold(strings.TrimSpace(q.Get("output_mode")), "buy")
	rows, stamp, err := app.planRegionPricesModes(ctx, ids, regionID, productID, inputBuy, outputBuy)
	if err != nil {
		logging.Errorf("planner: region prices: %v", err)
		return base, market, marketName, marketName + " prices are unavailable; default prices shown."
	}
	if stamp.IsZero() && len(rows) == 0 {
		return base, market, marketName, marketName + " has no market prices on file yet; default prices shown."
	}
	prices = make(map[int64]esi.MarketPrice, len(base))
	maps.Copy(prices, base)
	maps.Copy(prices, rows)
	inLabel, outLabel := "sell walk", "sell"
	if inputBuy {
		inLabel = "buy"
	}
	if outputBuy {
		outLabel = "buy"
	}
	note := "Inputs at " + marketName + " " + inLabel + "; output at " + outLabel
	if !stamp.IsZero() {
		note += " as of " + stamp.UTC().Format("2006-01-02 15:04")
	}
	note += "."
	return prices, market, marketName, note
}

// planBuildSystem resolves the ?system= build system (default
// Jita) and its manufacturing cost index. The field's face is a
// name, so a name resolves first and a numeric ID second; an
// unknown ?system= falls back to Jita. A system missing from
// static data keeps its numeric name ("System 30000142") while
// the index lookup still runs, so fees work wherever index rows
// exist. A missing index leaves fees unknown.
func (app *planner) planBuildSystem(ctx context.Context, raw string) (systemID int64, systemName string, index float64, indexKnown bool) {
	systemID = plannerDefaultSystemID
	if trimmed := strings.TrimSpace(raw); trimmed != "" {
		if n, err := strconv.ParseInt(trimmed, 10, 64); err == nil && n > 0 {
			systemID = n
		} else if sys, err := app.queries.GetSDESystemByName(ctx, trimmed); err == nil {
			systemID = sys.SystemID
		}
	}
	if sys, err := app.queries.GetSDESystem(ctx, systemID); err == nil && sys.Name != "" {
		systemName = sys.Name
	} else if name, ok := app.deps.CachedPlaceName(ctx, systemID); ok && name != "" {
		systemName = name
	} else {
		// Honest placeholder, same shape as everywhere else:
		// the warmer fills the cache and the name lands.
		app.deps.NotePlaceWant(ctx, systemID)
		systemName = "System " + strconv.FormatInt(systemID, 10)
	}
	row, err := app.queries.GetIndustryCostIndex(ctx, db.GetIndustryCostIndexParams{
		SolarSystemID: systemID, Activity: plannerCostActivity,
	})
	if err != nil {
		return systemID, systemName, 0, false
	}
	return systemID, systemName, row.CostIndex, true
}

// The SDE dogma attributes carrying facility bonuses. The
// engineering complexes publish their role bonus as straight
// multipliers (strEng*); rigs publish percent decreases
// (2593/2594) plus per-security-band effectiveness multipliers
// (2355/2356/2357). The values are uniform across every
// manufacturing rig family of a tier (verified against the
// SDE), so one representative rig per tier and kind speaks for
// the family the pilot would actually fit.
const (
	attrStrEngMatBonus  = 2600
	attrStrEngCostBonus = 2601
	attrStrEngTimeBonus = 2602
	attrRigTimeBonus    = 2593
	attrRigMatBonus     = 2594
	attrRigSecHi        = 2355
	attrRigSecLow       = 2356
	attrRigSecNull      = 2357
)

var (
	rigRepresentativeME = map[string]int64{"t1": 37146, "t2": 37147} // Standup M-Set Basic Medium Ship ME I/II
	rigRepresentativeTE = map[string]int64{"t1": 37162, "t2": 37153} // Standup M-Set Basic Small/Medium Ship TE I/II
	plannerStructures   = map[int64]string{35825: "Raitaru", 35826: "Azbel", 35827: "Sotiyo"}
)

// planFacility resolves the structure and ME/TE rig tiers into the
// engine's facility multipliers, all read from the local SDE:
// the structure's role bonus, and each rig tier's bonus scaled by the
// build system's security band exactly as the rig's own attributes
// prescribe. No structure (or an unknown one) is an NPC station:
// every factor 1 and no note. Rigs need a structure to hang on.
func (app *planner) planFacility(ctx context.Context, rawStructure, rawME, rawTE string, systemID int64) (matFactor, timeFactor, costFactor float64, note string, structureID int64, rigTier string) {
	matFactor, timeFactor, costFactor = 1, 1, 1
	structureID, _ = strconv.ParseInt(strings.TrimSpace(rawStructure), 10, 64)
	name, ok := plannerStructures[structureID]
	if !ok {
		return matFactor, timeFactor, costFactor, "", 0, ""
	}
	meTier := strings.ToLower(strings.TrimSpace(rawME))
	teTier := strings.ToLower(strings.TrimSpace(rawTE))
	meRig := rigRepresentativeME[meTier]
	if meRig == 0 {
		meTier = ""
	}
	teRig := rigRepresentativeTE[teTier]
	if teRig == 0 {
		teTier = ""
	}
	rigTier = meTier
	if rigTier == "" {
		rigTier = teTier
	}
	ids := []int64{structureID}
	if meRig > 0 {
		ids = append(ids, meRig)
	}
	if teRig > 0 {
		ids = append(ids, teRig)
	}
	attrs := make(map[int64]map[int64]float64)
	if rows, err := app.queries.ListSDETypeAttributesByIDs(ctx, ids); err == nil {
		for _, row := range rows {
			if attrs[row.TypeID] == nil {
				attrs[row.TypeID] = make(map[int64]float64)
			}
			attrs[row.TypeID][row.AttributeID] = row.Value
		}
	} else {
		logging.Errorf("planner: facility attributes: %v", err)
	}
	get := func(typeID, attr int64, def float64) float64 {
		if v, ok := attrs[typeID][attr]; ok && v != 0 {
			return v
		}
		return def
	}
	matFactor = get(structureID, attrStrEngMatBonus, 1)
	costFactor = get(structureID, attrStrEngCostBonus, 1)
	timeFactor = get(structureID, attrStrEngTimeBonus, 1)
	note = name
	if meRig > 0 || teRig > 0 {
		// The rig's own security multipliers, applied to the
		// build system's band; an unknown system earns the
		// high-sec multiplier, never a better one.
		secAttr := int64(attrRigSecHi)
		if systemID >= 31000000 && systemID < 32000000 {
			secAttr = attrRigSecNull
		} else if sys, err := app.queries.GetSDESystem(ctx, systemID); err == nil {
			switch {
			case sys.Security <= 0:
				secAttr = attrRigSecNull
			case sys.Security < 0.5:
				secAttr = attrRigSecLow
			}
		}
		if meRig > 0 {
			secMult := get(meRig, secAttr, 1)
			matFactor *= 1 + get(meRig, attrRigMatBonus, 0)/100*secMult
		}
		if teRig > 0 {
			secMult := get(teRig, secAttr, 1)
			timeFactor *= 1 + get(teRig, attrRigTimeBonus, 0)/100*secMult
		}
		switch {
		case meTier != "" && meTier == teTier:
			note += " · " + strings.ToUpper(meTier) + " rigs"
		case meTier != "" && teTier != "":
			note += " · " + strings.ToUpper(meTier) + " ME / " + strings.ToUpper(teTier) + " TE"
		case meTier != "":
			note += " · " + strings.ToUpper(meTier) + " ME rig"
		case teTier != "":
			note += " · " + strings.ToUpper(teTier) + " TE rig"
		}
	}
	return matFactor, timeFactor, costFactor, note, structureID, rigTier
}

// planJobTaxes resolves the job-fee terms that are neither the
// system index nor a structure bonus (buildplan.JobFee): the
// facility tax and whether an Alpha clone installs the job.
//
// The facility tax is 0.25% at an NPC station. At a player
// structure its owner sets it and nothing public says what it
// is, so it is whatever ?ftax= gives (a percentage) and zero
// until then; ?ftax= also overrides the NPC rate. Clone state is
// not in any ESI data the app holds either, so the Alpha tax is
// a setting too (?alpha=1), off by default.
func planJobTaxes(q url.Values, structureID int64) (facilityTax float64, alpha bool, note string) {
	facilityTax = buildplan.NPCFacilityTax
	if structureID != 0 {
		facilityTax = 0
	}
	if pct, err := strconv.ParseFloat(strings.TrimSpace(q.Get("ftax")), 64); err == nil && pct >= 0 && pct <= 100 {
		facilityTax = pct / 100
	}
	alpha = q.Get("alpha") == "1"
	note = "facility tax " + strconv.FormatFloat(facilityTax*100, 'f', -1, 64) + "% · SCC surcharge " +
		strconv.FormatFloat(buildplan.SCCSurcharge*100, 'f', -1, 64) + "%"
	if alpha {
		note += " · Alpha clone tax " + strconv.FormatFloat(buildplan.AlphaCloneTax*100, 'f', -1, 64) + "%"
	}
	return facilityTax, alpha, note
}

// planAdjustedMap builds the job-fee base from the guide: CCP's
// adjusted price only, as the game charges. An input without one adds
// nothing to the fee.
func planAdjustedMap(guide map[int64]esi.MarketPrice) map[int64]float64 {
	out := make(map[int64]float64, len(guide))
	for id, p := range guide {
		if p.AdjustedPrice > 0 {
			out[id] = p.AdjustedPrice
		}
	}
	return out
}

// planOriginOf builds the origin classifier for one plan: one
// batched group lookup over the tree's types, then the pure
// classifier. A failed lookup degrades to PI-only origins.
func (app *planner) planOriginOf(ctx context.Context, root *buildplan.Node) func(int64, string) (string, string) {
	seen := make(map[int64]bool)
	var ids []int64
	buildplan.Walk(root, func(n *buildplan.Node) {
		if !seen[n.TypeID] {
			seen[n.TypeID] = true
			ids = append(ids, n.TypeID)
		}
	})
	groups := make(map[int64]string, len(ids))
	if rows, err := app.queries.ListSDETypeGroups(ctx, ids); err == nil {
		for _, r := range rows {
			groups[r.TypeID] = r.GroupName
		}
	}
	return planOriginClassifier(groups)
}

// planPayloadArgs is a built plan and what buildPlanPayloadView
// labels it with: the request, the prices and market it was built
// with, the scope's stock and characters, and the build system.
type planPayloadArgs struct {
	Query                          url.Values
	Result                         *buildplan.Result
	Prices                         map[int64]esi.MarketPrice
	Market, MarketName, PricesNote string
	Stock                          map[int64]int64
	Scoped                         plannerScopeData
	Chars                          []db.Character
	ProductID                      int64
	SystemID                       int64
	SystemName                     string
	Index                          float64
	IndexKnown                     bool
	NameOf                         func(int64) string
}

// buildPlanPayloadView shapes the interactive blob around a
// built plan: skill factor, slots, the tree DTO and the canonical
// preset totals, labelled with the market and build system the
// caller built it with. It never expands the tree again.
func (app *planner) buildPlanPayloadView(ctx context.Context, a planPayloadArgs) (template.JS, *planPayload) {
	q, res, prices, stock, scoped, chars := a.Query, a.Result, a.Prices, a.Stock, a.Scoped, a.Chars
	market, marketName, pricesNote := a.Market, a.MarketName, a.PricesNote
	productID, systemID, systemName := a.ProductID, a.SystemID, a.SystemName
	index, indexKnown, nameOf := a.Index, a.IndexKnown, a.NameOf
	owner := planOwner(chars, app.deps.SessionCharacterID(ctx))
	factor, timeNote := planTimeFactor(q.Get("timef"), app.planTimeSkills(ctx), scoped, owner)
	slots, slotsNote := planSlots(q.Get("slots"), app.deps.SlotSkillIDs(ctx), scoped, owner)
	unitOf := func(id int64) (float64, bool) { return buildplan.UnitPrice(prices, id) }
	walkRegion := planMarketRegion(q.Get("market"))
	if walkRegion == 0 {
		walkRegion = plannerForgeRegionID
	}
	var depth map[int64][][2]int64
	if !strings.EqualFold(strings.TrimSpace(q.Get("input_mode")), "buy") {
		depth = app.planSellDepth(ctx, res.Root, walkRegion)
	}
	rxSlots, rxSlotsNote := planReactionSlots(q.Get("rslots"), scoped, owner)
	counts := planSlotCount{Mfg: slots, Rx: rxSlots}
	p := buildPlanPayload(res, productID, prices, depth, unitOf, factor, counts, stock, nameOf, app.planOriginOf(ctx, res.Root))
	if preset, ov, ok := planMaskFromQuery(q); ok {
		custom := planTotalsFor(res.Root, preset, ov, prices, depth, unitOf, factor, counts, stock, nameOf)
		p.Custom = &custom
	}
	p.Market, p.MarketName = market, marketName
	p.SystemID, p.SystemName = systemID, systemName
	p.IndexKnown = indexKnown
	if indexKnown {
		p.IndexPct = index * 100
	}
	p.PricesNote = pricesNote
	p.Slots, p.SlotsNote = slots, slotsNote
	p.RxSlots, p.RxSlotsNote = rxSlots, rxSlotsNote
	p.RxEnabled = app.deps.ModuleEnabled("reactions")
	p.RxFacility = strings.TrimSpace(q.Get("rfac"))
	p.RxSlotsFree, p.RxSlotsTotal, p.RxSlotsKnown = app.planFreeReactionSlots(ctx, chars, scoped)
	p.TimeNote = timeNote
	if owner != nil {
		p.Owner = owner.Name
	}
	p.OwnerNote = planOwnerNote(owner, chars)
	raw, err := json.Marshal(p)
	if err != nil {
		logging.Errorf("planner: payload for product %d: %v", productID, err)
		return "", p
	}
	return template.JS(raw), p
}
