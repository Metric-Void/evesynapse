package reactions

import (
	"context"
	"errors"
	"math"
	"net/http"
	"sort"
	"strconv"
	"strings"
	"time"

	"evesynapse/internal/app/chainmap"
	"evesynapse/internal/app/module"
	db "evesynapse/internal/db/sqlc"
	"evesynapse/internal/esi"
	"evesynapse/internal/pricing"
	"evesynapse/internal/reactionplan"
)

// Hauling load references: a Deep Space Transport's fleet hangar and
// a jump freighter's hold, both trained and fitted for cargo.
const (
	dstM3 = 62500.0
	jfM3  = 360000.0
)

// maxPaste caps the pasted stock text.
const maxPaste = 8000

// plannerView is the Chain Planner page.
type plannerView struct {
	Targets         []targetGroup
	TargetID        int64
	Target          string
	Mode            string // runs | fill
	Stages          []pill
	Finish          string
	RunsText        string
	SlotsText       string
	DaysText        string
	MaxJobs         []pill
	MinSplits       []pill
	Sub             bool
	Hangar          bool
	Paste           string
	HangarNote      string
	Overrides       string
	BuyCats         string
	Cats            []catToggle
	Note            string
	Warn            string
	Liquidity       string
	SettingsSummary string
	EditHref        string
	EditOpen        bool
	MaxJobVal       string
	MinSplitVal     string
	StagesVal       string

	KPIs              []kpi
	Breakdown         *profitBreakdown
	Map               chainmap.Map
	Shop              []shopRow
	Multibuy          string
	ShopTotal         string
	BasketName        string
	Excess            []excessRow
	Schedule          []schedRow
	SchedNote         string
	SchedView         string // list | timeline
	SchedListHref     string
	SchedTimelineHref string
	Timeline          *ganttTimeline
	Assign            []assignRow
	OptimizeHref      string

	SignedIn      bool
	Installed     []installedRow
	InstalledNote string

	CSVHref      string
	SkillCheck   *skillCheck
	Tab          string // chain | sched | shop | jobs
	TabChainHref string
	TabSchedHref string
	TabShopHref  string
	TabJobsHref  string
}

type skillCheck struct {
	Known   bool
	CanRun  bool
	Heading string
	Tip     string
	Note    string
	Lines   []string
}

// installedRow is one reaction job already running for a selected
// pilot.
type installedRow struct {
	TypeID   int64
	Name     string
	Category string
	Pilot    string
	Runs     string
	Units    string
	Ends     string
	Until    string // RFC3339 for the countdown
	Paused   bool
	InChain  bool
}

type targetGroup struct {
	Label   string
	Options []module.NamedChoice
}

// catToggle is a family's React all / Buy all pair.
type catToggle struct {
	Label     string
	CatKey    string
	ReactHref string
	BuyHref   string
	Bought    bool
}

type kpi struct {
	Label, Value, Sub, Tone string
	ModalID                 string
	FallbackHref            string
	ActionLabel             string
}

type shopRow struct {
	TypeID int64
	Name   string
	Need   string
	Stock  string
	ToBuy  string
	Cost   string
	cost   float64
}

type excessRow struct {
	TypeID int64
	Name   string
	Units  string
	Value  string
}

type schedRow struct {
	Name     string
	Category string
	CatKey   string
	Jobs     []string
}

type assignRow struct {
	Name  string
	Slots string
	Jobs  []string
}

// profitBreakdown feeds the profit breakdown modal (and its no-JS
// fallback section): stacked bar segments, exact cost lines and sale
// scenarios.
type profitBreakdown struct {
	Revenue     string
	Inputs      string
	JobFees     string
	Hauling     string
	SalesFees   string
	NetProfit   string
	NetMargin   string
	ExcessValue string
	Tone        string
	HasHauling  bool
	HasExcess   bool
	Bars        []breakdownSeg
	Scenarios   []saleScenario
}

type breakdownSeg struct {
	Label string
	Value string
	Pct   string
	W     string
	Cls   string
}

type saleScenario struct {
	Label     string
	UnitPrice string
	Revenue   string
	NetProfit string
	Margin    string
	Note      string
	Tone      string
	Active    bool
}

// ganttTimeline is the compact Gantt rendered inside the Job schedule
// panel: one lane per pilot (or slot group), with each stage starting
// after the stage below finishes in InOrder mode.
type ganttTimeline struct {
	TotalText string
	Ticks     []ganttTick
	Lanes     []ganttLane
}

type ganttTick struct {
	Label string
	Left  string
}

type ganttLane struct {
	Name string
	Sub  string
	Rows []ganttRow
}

type ganttRow struct {
	Bars []ganttBar
}

type ganttBar struct {
	Name   string
	CatKey string
	Runs   string
	Dur    string
	Left   string
	W      string
	Title  string
}

var maxJobChoices = []struct{ hours, label string }{
	{"23", "23h (daily login)"},
	{"70", "2d 22h"},
	{"166", "6d 22h (weekly)"},
	{"0", "No limit"},
}

var minSplitChoices = []struct{ hours, label string }{
	{"0", "Do not split for slots"},
	{"1", "Split to 1h jobs"},
	{"4", "Split to 4h jobs"},
	{"12", "Split to 12h jobs"},
}

func handlePlanner(deps module.Deps) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		ctx := r.Context()
		q := r.URL.Query()
		p := newPageCtx(ctx, deps, q, plannerPath)
		defer p.closeExact()
		v := buildPlanner(ctx, p)
		if q.Get("format") == "csv" && len(v.KPIs) > 0 {
			serveReactionPlanCSV(w, deps, v)
			return
		}
		data := &PageData{ShellData: deps.PageShell(ctx), Ctx: p, Planner: v}
		deps.Render(ctx, w, http.StatusOK, "reactions_plan.html", data)
	}
}

func serveReactionPlanCSV(w http.ResponseWriter, deps module.Deps, v *plannerView) {
	header := []string{"Stage", "Item", "Action", "Cost", "Summary", "Feeds"}
	var rows [][]string
	for _, st := range v.Map.Stages {
		for _, c := range st.Cards {
			rows = append(rows, []string{st.Label, c.Name, c.Chip, c.Cost, c.Meta, c.Note})
		}
	}
	if len(v.Shop) > 0 {
		rows = append(rows, []string{"", "", "", "", "", ""})
		rows = append(rows, []string{"Shopping list", "Need", "In stock", "To buy", "Cost", ""})
		for _, s := range v.Shop {
			rows = append(rows, []string{s.Name, s.Need, s.Stock, s.ToBuy, s.Cost, ""})
		}
	}
	deps.ServeCSV(w, "reaction-plan", header, rows)
}

// planRun is one planner render, built in steps: the target and
// settings, the choices and prices, running jobs and stock, the plan,
// then each part of the page.
type planRun struct {
	p        *pageCtx
	g        *graph
	v        *plannerView
	signedIn bool

	target  int64
	runs    int64
	slots   int
	days    float64
	stages  reactionplan.Stages
	choices reactionplan.Choices
	opt     reactionplan.Options // the clean plan: no stock or running jobs
	netted  reactionplan.Options // the plan that schedules: both netted

	pr     reactionplan.Pricing
	prices map[int64]pricing.ItemPrice

	stock   map[int64]int64
	runRuns map[int64]int64
	runEnd  map[int64]time.Time

	plan   *reactionplan.Plan // netted
	clean  *reactionplan.Plan // whole batch
	e      reactionplan.Economics
	ne     reactionplan.Economics
	priced bool
}

func buildPlanner(ctx context.Context, p *pageCtx) *plannerView {
	r := &planRun{p: p, g: p.g, v: &plannerView{}, signedIn: len(p.Chars) > 0}
	v := r.v
	if len(r.g.formulas) == 0 {
		v.Warn = "No reaction formulas on file yet: the static data import has not run."
		return v
	}
	r.readTarget()
	r.readSettings(ctx)
	r.readChoices(ctx)
	r.readRunningAndStock(ctx)
	if !r.buildPlans() {
		return v
	}
	r.categoryToggles()
	r.kpisAndShopping(ctx)
	v.Map = r.buildStages()
	r.excess()
	r.schedule()
	r.installed()
	r.buildSkillCheck()
	r.buildSummary()
	if p.Facility.Warn != "" {
		if v.Warn == "" {
			v.Warn = p.Facility.Warn + "."
		} else {
			v.Warn = p.Facility.Warn + ". " + v.Warn
		}
	}
	return v
}

// readTarget picks the target (the query's, else Ferrogel, else the
// first formula) and lists the formulas for the picker.
func (r *planRun) readTarget() {
	g, v := r.g, r.v
	if n, err := strconv.ParseInt(r.p.q.Get("target"), 10, 64); err == nil && g.book[n] != nil {
		r.target = n
	}
	if r.target == 0 {
		if id, ok := g.byName["ferrogel"]; ok && g.book[id] != nil {
			r.target = id
		} else {
			r.target = g.formulas[0].ProductTypeID
		}
	}
	v.TargetID, v.Target = r.target, g.name(r.target)
	for _, c := range reactionplan.Categories {
		grp := targetGroup{Label: c.Label()}
		for _, f := range g.formulas {
			if f.Category == c {
				grp.Options = append(grp.Options, module.NamedChoice{ID: f.ProductTypeID, Name: g.name(f.ProductTypeID), Selected: f.ProductTypeID == r.target})
			}
		}
		if len(grp.Options) > 0 {
			v.Targets = append(v.Targets, grp)
		}
	}
}

// readSettings reads the mode, runs, slots, window, job length, split
// and stage model.
func (r *planRun) readSettings(ctx context.Context) {
	p, v, q := r.p, r.v, r.p.q
	tf := r.g.book[r.target]
	v.Mode = "runs"
	if m := q.Get("mode"); m == "fill" || (m == "" && r.signedIn && p.SlotsFree > 0) {
		v.Mode = "fill"
	}
	r.opt = reactionplan.Options{Facility: p.Facility.Fac, ReactionsLevel: p.Level, ProductFactors: p.productFacility()}
	r.runs = 1
	if _, targetTF, ok := r.opt.ProductFactor(r.target); ok {
		r.runs = reactionplan.RunsPerDay(tf, targetTF)
	}
	if n, err := strconv.ParseInt(q.Get("runs"), 10, 64); err == nil && n > 0 && n <= 1_000_000 {
		r.runs = n
	}
	v.RunsText = strconv.FormatInt(r.runs, 10)
	r.slots = 1
	if r.signedIn {
		r.slots = max(1, p.SlotsFree)
	}
	if n, err := strconv.Atoi(q.Get("slots")); err == nil && n > 0 && n <= 500 {
		r.slots = n
	}
	v.SlotsText = strconv.Itoa(r.slots)
	r.days = 1.0
	if d, err := strconv.ParseFloat(q.Get("days"), 64); err == nil && d > 0 && d <= 60 {
		r.days = d
	}
	v.DaysText = strconv.FormatFloat(r.days, 'f', -1, 64)
	maxJob := q.Get("maxjob")
	if !q.Has("maxjob") && p.hasPrefs && p.prefs.MaxJob != "" {
		maxJob = p.prefs.MaxJob
	}
	if maxJob == "" {
		maxJob = "23"
	}
	v.MaxJobVal = maxJob
	for _, c := range maxJobChoices {
		v.MaxJobs = append(v.MaxJobs, pill{Key: c.hours, Label: c.label, On: c.hours == maxJob})
	}
	maxJobH, _ := strconv.ParseFloat(maxJob, 64)
	minSplit := q.Get("minsplit")
	if !q.Has("minsplit") && p.hasPrefs && p.prefs.MinSplit != "" {
		minSplit = p.prefs.MinSplit
	}
	if minSplit == "" {
		minSplit = "0"
	}
	v.MinSplitVal = minSplit
	for _, c := range minSplitChoices {
		v.MinSplits = append(v.MinSplits, pill{Key: c.hours, Label: c.label, On: c.hours == minSplit})
	}
	minSplitH, _ := strconv.ParseFloat(minSplit, 64)
	stagesStr := q.Get("stages")
	if !q.Has("stages") && p.hasPrefs && p.prefs.Stages != "" {
		stagesStr = p.prefs.Stages
	}
	r.stages = reactionplan.InOrder
	v.StagesVal = "order"
	if stagesStr == "side" {
		r.stages = reactionplan.SideBySide
		v.StagesVal = "side"
	}
	v.Stages = []pill{
		{Key: "order", Label: "In order (from stock on hand)", On: r.stages == reactionplan.InOrder},
		{Key: "side", Label: "Side by side (standing chain)", On: r.stages == reactionplan.SideBySide},
	}
	if q.Has("sub") {
		v.Sub = q.Get("sub") != "0"
	} else if p.hasPrefs {
		v.Sub = p.prefs.SubRunning
	} else {
		v.Sub = true
	}
	if q.Has("hangar") {
		v.Hangar = q.Get("hangar") != "0"
	} else if p.hasPrefs {
		v.Hangar = p.prefs.SubHangar
	} else {
		v.Hangar = true
	}
	v.Paste = q.Get("paste")
	if len(v.Paste) > maxPaste {
		v.Paste = v.Paste[:maxPaste]
	}
	v.EditOpen = q.Get("edit") == "1"
	v.SchedView = "list"
	if q.Get("sched") == "timeline" {
		v.SchedView = "timeline"
	}
	p.savePrefs(ctx, maxJob, v.StagesVal, minSplit, v.Sub, v.Hangar, true)
	r.opt.MaxJobSeconds = int64(maxJobH * 3600)
	r.opt.MinSplitSeconds = int64(minSplitH * 3600)
	r.opt.Slots = r.slots
}

// readChoices reads the bought families and per-product overrides,
// prices everything the formulas touch once, and runs Optimize chain
// when asked.
func (r *planRun) readChoices(ctx context.Context) {
	g, q := r.g, r.p.q
	r.choices = reactionplan.Choices{BuyCategory: map[reactionplan.Category]bool{}, Override: map[int64]bool{}}
	for _, c := range strings.Split(q.Get("buy"), ",") {
		if cat := reactionplan.Category(strings.TrimSpace(c)); cat.Label() != "" {
			r.choices.BuyCategory[cat] = true
		}
	}
	for _, o := range strings.Split(q.Get("o"), ",") {
		id, side, ok := strings.Cut(strings.TrimSpace(o), ":")
		n, err := strconv.ParseInt(id, 10, 64)
		if !ok || err != nil || g.book[n] == nil {
			continue
		}
		r.choices.Override[n] = side == "r"
	}
	r.opt.Choices = r.choices
	outputs := map[int64]bool{}
	for _, f := range g.formulas {
		outputs[f.ProductTypeID] = true
	}
	in, out, prices := r.p.unitPrices(ctx, g.typeIDs(), outputs)
	r.prices = prices
	r.pr = r.p.pricing(ctx, in, out)
	if q.Get("optimize") == "1" {
		r.choices = optimize(g, r.target, r.opt, r.pr)
		r.opt.Choices = r.choices
	}
	r.v.Overrides = encodeOverrides(r.choices.Override)
	r.v.BuyCats = encodeCats(r.choices.BuyCategory)
}

// readRunningAndStock nets running reaction jobs and stock (hangars and
// pasted lines) into the plan that schedules.
func (r *planRun) readRunningAndStock(ctx context.Context) {
	p, g, v := r.p, r.g, r.v
	r.netted = r.opt
	r.runRuns, r.runEnd = map[int64]int64{}, map[int64]time.Time{}
	if v.Sub {
		running := map[int64]int64{}
		for _, c := range p.Chars {
			for _, j := range c.Jobs {
				f := g.book[j.ProductID]
				if f == nil {
					continue
				}
				running[j.ProductID] += j.Runs * f.ProductQuantity
				r.runRuns[j.ProductID] += j.Runs
				if j.End.After(r.runEnd[j.ProductID]) {
					r.runEnd[j.ProductID] = j.End
				}
			}
		}
		r.netted.Running = running
	}
	r.stock = map[int64]int64{}
	if v.Hangar && r.signedIn {
		loaded := 0
		for _, c := range p.Chars {
			var assets []esi.Asset
			if p.deps.LoadCorpSnapshot(ctx, c.ID, esi.SnapAssets, &assets) {
				loaded++
				for _, a := range assets {
					if a.Quantity > 0 && g.names[a.TypeID] != "" {
						r.stock[a.TypeID] += a.Quantity
					}
				}
			}
		}
		v.HangarNote = "Stock from every hangar of " + plural(loaded, "selected pilot") + "."
	}
	pasted, unknown := parseStock(g, v.Paste)
	for id, n := range pasted {
		r.stock[id] += n
	}
	if unknown > 0 {
		v.Note = plural(unknown, "pasted line") + " named no reaction input and were skipped."
	}
	r.netted.Stock = r.stock
}

// buildPlans plans the target (target runs, or the most runs that fill
// the slots), then the whole batch without stock or running jobs for
// the profit figures. False when no plan can be made.
func (r *planRun) buildPlans() bool {
	v := r.v
	var err error
	if v.Mode == "fill" {
		r.plan, err = reactionplan.FillSlots(r.g.book, r.target, r.slots, int64(r.days*86400), r.stages, r.netted)
		if errors.Is(err, reactionplan.ErrUnsupportedFacility) {
			v.Warn = "This exact facility cannot resolve reaction factors for " + v.Target + ". Check its assumed reaction service and exact rig fit."
			return false
		}
		if errors.Is(err, reactionplan.ErrWindowTooShort) {
			v.Warn = "One run of this chain does not fit " + plural(r.slots, "slot") + " in " + v.DaysText + " days: showing one run."
		}
	} else {
		r.plan, err = reactionplan.Build(r.g.book, r.target, r.runs, r.netted)
		if errors.Is(err, reactionplan.ErrUnsupportedFacility) {
			v.Warn = "This exact facility cannot resolve reaction factors for " + v.Target + ". Check its assumed reaction service and exact rig fit."
			return false
		}
	}
	if r.plan == nil {
		v.Warn = "This product has no reaction formula."
		return false
	}
	if v.Mode == "fill" {
		v.RunsText = strconv.FormatInt(r.plan.TargetRuns, 10)
	}
	r.clean, _ = reactionplan.Build(r.g.book, r.target, r.plan.TargetRuns, r.opt)
	r.e = reactionplan.Price(r.clean, r.p.Facility.Fac, r.pr)
	r.ne = reactionplan.Price(r.plan, r.p.Facility.Fac, r.pr)
	r.priced = len(r.e.Missing) == 0
	r.noteUnsupported(r.plan)
	return true
}

// noteUnsupported tells the reader when an exact fitting could not resolve
// an intermediate's reaction factors and the line was safely omitted (bought
// instead of using a flattened tier estimate).
func (r *planRun) noteUnsupported(p *reactionplan.Plan) {
	if p == nil {
		return
	}
	seen := map[int64]bool{}
	var names []string
	for _, id := range p.Bought {
		n := p.Nodes[id]
		if n == nil || !n.Unsupported || seen[id] {
			continue
		}
		seen[id] = true
		names = append(names, r.g.name(id))
	}
	if len(names) == 0 {
		return
	}
	sort.Strings(names)
	msg := "Exact facility cannot resolve reaction factors for " + strings.Join(names, ", ") + "; those lines are treated as bought."
	if r.v.Note == "" {
		r.v.Note = msg
	} else {
		r.v.Note += " " + msg
	}
}

// categoryToggles offers React all and Buy all for each family the
// chain uses, and the Optimize chain link.
func (r *planRun) categoryToggles() {
	p, g, v, choices := r.p, r.g, r.v, r.choices
	present := map[reactionplan.Category]bool{}
	for _, n := range r.clean.Nodes {
		if n.Reactable && n.TypeID != r.target {
			present[n.Category] = true
		}
	}
	for _, c := range reactionplan.Categories {
		if !present[c] {
			continue
		}
		react, buy := cloneCats(choices.BuyCategory), cloneCats(choices.BuyCategory)
		delete(react, c)
		buy[c] = true
		v.Cats = append(v.Cats, catToggle{
			Label:     c.Label(),
			CatKey:    string(c),
			Bought:    choices.BuyCategory[c],
			ReactHref: p.planHref(v, map[string]string{"buy": encodeCats(react), "o": encodeOverrides(withoutCat(g, choices.Override, c)), "optimize": ""}),
			BuyHref:   p.planHref(v, map[string]string{"buy": encodeCats(buy), "o": encodeOverrides(withoutCat(g, choices.Override, c)), "optimize": ""}),
		})
	}
	v.OptimizeHref = p.planHref(v, map[string]string{"optimize": "1", "o": "", "buy": ""})
}

// kpisAndShopping fills the stat tiles, the shopping list and the
// multibuy text, and the thin market warning.
func (r *planRun) kpisAndShopping(ctx context.Context) {
	p, g, v, plan, e, ne, pr := r.p, r.g, r.v, r.plan, r.e, r.ne, r.pr
	profit, margin, perSlot := "-", "", "-"
	tone := ""
	if r.priced {
		profit = isk(e.NetProfit) + " ISK"
		margin = signedPct(e.NetMarginPct) + " net"
		perSlot = isk(e.ISKPerSlotDay)
		tone = "good"
		if e.NetProfit < 0 {
			tone = "bad"
		}
	} else {
		margin = plural(len(e.Missing), "item") + " without a price"
	}
	if e.ExcessValue > 0 {
		margin += " · Excess " + isk(e.ExcessValue)
	}
	shopCost := 0.0
	for _, id := range plan.Bought {
		n := plan.Nodes[id]
		if n.Need <= 0 {
			continue
		}
		price := pr.Input[id]
		c := float64(n.ToBuy) * price * (1 + pr.InputBroker)
		shopCost += c
		row := shopRow{TypeID: id, Name: g.name(id), Need: esi.FormatInt(n.Need), Stock: esi.FormatInt(n.FromStock), ToBuy: esi.FormatInt(n.ToBuy), Cost: "-", cost: c}
		if price > 0 {
			row.Cost = isk(c)
		} else {
			row.cost = -1
		}
		v.Shop = append(v.Shop, row)
	}
	sort.SliceStable(v.Shop, func(i, j int) bool { return v.Shop[i].cost > v.Shop[j].cost })
	var mb strings.Builder
	for _, row := range v.Shop {
		if n := plan.Nodes[row.TypeID].ToBuy; n > 0 {
			mb.WriteString(row.Name + "\t" + strconv.FormatInt(n, 10) + "\n")
		}
	}
	v.Multibuy = strings.TrimRight(mb.String(), "\n")
	v.ShopTotal = isk(shopCost)
	bName := v.Target + " (" + plural(int(plan.TargetRuns), "run") + ") inputs"
	if runes := []rune(bName); len(runes) > 60 {
		bName = string(runes[:60])
	}
	v.BasketName = bName
	jobFees := "-"
	if ne.FeesKnown {
		jobFees = isk(ne.JobFees)
	}
	buyM3 := 0.0
	for _, id := range plan.Bought {
		buyM3 += float64(plan.Nodes[id].ToBuy) * g.volumes[id]
	}
	outM3 := ne.OutputM3
	haul := "No hauling cost set"
	if p.Haul > 0 {
		haul = "Hauling cost " + isk(p.Haul*(buyM3+outM3))
	}
	haul += " · " + strconv.FormatFloat(math.Ceil(buyM3/dstM3), 'f', 0, 64) + " DST / " + strconv.FormatFloat(math.Ceil(buyM3/jfM3), 'f', 0, 64) + " JF"
	depth, depthSub := "-", "No trades in 7 days in "+p.regionName
	// A batch bigger than what the market trades in a week cannot all
	// sell at the output price: the profit tiles say so.
	sellable := false
	weekUnits := int64(0)
	demandRow, hasDemand := reactionDemand(ctx, p.deps, p.RegionID, r.g)[r.target]
	if hasDemand {
		weekUnits = int64(math.Round(demandRow.AvgVol7d * 7))
		if dm := reactionplan.DemandOf(e.OutputUnits, demandRow.AvgVol7d); dm.Known {
			sellable = dm.ShareOf7dPct <= 100
			depth = groupedPct(dm.ShareOf7dPct)
			depthSub = esi.FormatInt(e.OutputUnits) + " of " + esi.FormatInt(weekUnits) + " units traded in 7 days in " + p.regionName
			if demandRow.Signal != "" {
				depthSub += " · " + demandRow.Signal
			}
		}
	}
	depthTone := ""
	if !sellable && e.OutputUnits > 0 {
		depthTone = "warn"
		if r.priced {
			tone = "warn"
		}
		v.Liquidity = "This plan makes " + esi.FormatInt(e.OutputUnits) + " " + v.Target + " and " + p.regionName +
			" trades " + esi.FormatInt(weekUnits) + " in 7 days. The profit assumes every unit sells at the output price; most of it will not sell there soon."
		if hasDemand && demandRow.TradedAvg7d > 0 && demandRow.AvgVol7d > 0 {
			vwapBatch := float64(e.OutputUnits) * demandRow.TradedAvg7d
			daysToSell := float64(e.OutputUnits) / demandRow.AvgVol7d
			daysStr := strconv.FormatFloat(math.Round(daysToSell), 'f', 0, 64) + " days"
			if daysToSell < 1.5 {
				daysStr = strconv.FormatFloat(daysToSell, 'f', 1, 64) + " days"
			}
			v.Liquidity += " At VWAP (7d) of " + isk(demandRow.TradedAvg7d) + " the batch is worth " + isk(vwapBatch) + "; at the current volume it takes about " + daysStr + " to sell."
		}
	}
	if r.priced {
		v.Breakdown = r.buildBreakdown(demandRow, hasDemand)
	}
	// Each tile says which batch it counts: the profit figures are
	// for the whole target (running runs included), the shopping and
	// hauling figures for what is still to start after stock and
	// running jobs.
	root := plan.Nodes[r.target]
	whole := "Whole batch, " + plural(int(plan.TargetRuns), "run")
	if running := plan.TargetRuns - root.Runs; running > 0 {
		whole += " (" + esi.FormatInt(running) + " running, " + esi.FormatInt(root.Runs) + " to start)"
	}
	left := ""
	if root.Runs != plan.TargetRuns || len(r.stock) > 0 {
		left = "For the " + plural(int(root.Runs), "run") + " to start, after stock: "
	}
	profitKPI := kpi{Label: "Net Profit & Margin", Value: profit, Sub: whole + " · " + margin, Tone: tone}
	if v.Breakdown != nil {
		profitKPI.ModalID = "rx-profit-modal"
		profitKPI.FallbackHref = "#rx-breakdown"
		profitKPI.ActionLabel = "Breakdown"
	}
	v.KPIs = []kpi{
		profitKPI,
		{Label: "ISK / slot / day", Value: perSlot, Sub: whole + ": " + plural(r.clean.JobCount, "job") + ", " + strconv.FormatFloat(float64(r.clean.SlotSeconds)/86400, 'f', 1, 64) + " slot-days"},
		{Label: "Shopping + job fees", Value: isk(shopCost + ne.JobFees), Sub: left + "materials " + isk(shopCost) + " · jobs " + jobFees},
		{Label: "Hauling & compression", Value: esi.FormatInt(int64(math.Round(buyM3))) + " → " + esi.FormatInt(int64(math.Round(outM3))) + " m³", Sub: left + lowerFirst(haul, left != "")},
		{Label: "Output vs 7d volume", Value: depth, Sub: depthSub, Tone: depthTone},
	}
}

// excess lists the intermediates whole runs make beyond the need.
func (r *planRun) excess() {
	for _, id := range r.plan.Reacted {
		n := r.plan.Nodes[id]
		if id != r.target && n.Excess > 0 {
			r.v.Excess = append(r.v.Excess, excessRow{TypeID: id, Name: r.g.name(id), Units: esi.FormatInt(n.Excess), Value: valueOrGap(float64(n.Excess), r.pr.Input[id])})
		}
	}
}

// schedule lists the jobs deepest stage first (what to start first),
// the finish time under the stage model, and each pilot's batch.
func (r *planRun) schedule() {
	p, g, v, plan, opt := r.p, r.g, r.v, r.plan, r.opt
	v.SchedListHref = p.planHref(v, map[string]string{"sched": ""})
	v.SchedTimelineHref = p.planHref(v, map[string]string{"sched": "timeline"})
	order := append([]int64(nil), plan.Reacted...)
	sort.SliceStable(order, func(i, j int) bool { return plan.Nodes[order[i]].Depth > plan.Nodes[order[j]].Depth })
	type flatJob struct {
		name    string
		catKey  string
		depth   int
		runs    int64
		seconds int64
	}
	var flat []flatJob
	for _, id := range order {
		n := plan.Nodes[id]
		if n.Runs <= 0 {
			continue
		}
		row := schedRow{Name: g.name(id), Category: n.Category.Label(), CatKey: string(n.Category)}
		for _, j := range n.Jobs {
			row.Jobs = append(row.Jobs, strconv.Itoa(j.Count)+" × "+plural(int(j.Runs), "run")+" · "+dur(j.Seconds)+" each")
			for range j.Count {
				flat = append(flat, flatJob{g.name(id), string(n.Category), n.Depth, j.Runs, j.Seconds})
			}
		}
		v.Schedule = append(v.Schedule, row)
	}
	capText := "no job length cap"
	if opt.MaxJobSeconds > 0 {
		capText = "max " + dur(opt.MaxJobSeconds) + " per job"
	}
	v.SchedNote = plural(plan.JobCount, "job") + " across " + plural(r.slots, "free slot") + " (" + capText + ")"
	if plan.JobCount > 0 {
		how := "stages in order: each waits for the stage below it"
		if r.stages == reactionplan.SideBySide {
			how = "stages side by side: lower stages' output already on hand"
		}
		v.Finish = "Finishes in " + dur(reactionplan.Makespan(plan, r.slots, r.stages)) + " on " + plural(r.slots, "slot") + ", " + how + "."
		r.buildTimeline()
	}
	// Per-pilot batches: each pilot takes jobs up to its free slots,
	// in schedule order; what is left waits for the next round.
	if !r.signedIn || len(flat) == 0 {
		return
	}
	i := 0
	for _, c := range p.Chars {
		if c.Free <= 0 {
			continue
		}
		ar := assignRow{Name: c.Name, Slots: strconv.Itoa(c.Free) + " free"}
		counts := map[string]int{}
		var keys []string
		for k := 0; k < c.Free && i < len(flat); k++ {
			key := flat[i].name + " · " + plural(int(flat[i].runs), "run")
			if counts[key] == 0 {
				keys = append(keys, key)
			}
			counts[key]++
			i++
		}
		for _, k := range keys {
			ar.Jobs = append(ar.Jobs, strconv.Itoa(counts[k])+" × "+k)
		}
		if len(ar.Jobs) > 0 {
			v.Assign = append(v.Assign, ar)
		}
	}
	if i < len(flat) {
		v.Assign = append(v.Assign, assignRow{Name: "Next round", Slots: plural(len(flat)-i, "job"), Jobs: []string{"Start as slots free up."}})
	}
}

// installed lists the selected pilots' installed reaction jobs,
// soonest first, marked where they feed this chain.
func (r *planRun) installed() {
	p, g, v := r.p, r.g, r.v
	v.SignedIn = r.signedIn
	var jobs []runningJob
	for _, c := range p.Chars {
		jobs = append(jobs, c.Jobs...)
	}
	sort.SliceStable(jobs, func(i, j int) bool { return jobs[i].End.Before(jobs[j].End) })
	for _, j := range jobs {
		row := installedRow{TypeID: j.ProductID, Name: g.name(j.ProductID), Pilot: j.CharName, Runs: esi.FormatInt(j.Runs), Units: "-", Paused: j.Paused}
		if f := g.book[j.ProductID]; f != nil {
			row.Category = f.Category.Label()
			row.Units = esi.FormatInt(j.Runs * f.ProductQuantity)
		}
		if n := r.plan.Nodes[j.ProductID]; n != nil && n.Formula != nil {
			row.InChain = true
		}
		switch {
		case j.Paused:
			row.Ends = "Paused"
		case !j.End.IsZero() && !j.End.After(time.Now()):
			row.Ends = "Ready to deliver"
		case !j.End.IsZero():
			row.Until = j.End.UTC().Format(time.RFC3339)
			row.Ends = dur(int64(time.Until(j.End).Seconds()))
		}
		v.Installed = append(v.Installed, row)
	}
	switch {
	case !r.signedIn:
		v.InstalledNote = "Sign in to see your installed reaction jobs."
	case len(v.Installed) == 0:
		v.InstalledNote = "No reaction jobs running for the selected pilots."
	case v.Sub:
		v.InstalledNote = "Jobs marked In this chain are netted out of the plan."
	default:
		v.InstalledNote = "Subtract running jobs is off: the plan ignores these."
	}
}

// lowerFirst lowercases a sentence's first letter when it follows a
// label in the same line.
func lowerFirst(s string, after bool) string {
	if !after || s == "" {
		return s
	}
	return strings.ToLower(s[:1]) + s[1:]
}

// groupedPct is a percentage with one decimal and thousands grouped.
func groupedPct(v float64) string {
	whole := int64(v)
	tenth := int64(math.Round((v - float64(whole)) * 10))
	if tenth == 10 {
		whole, tenth = whole+1, 0
	}
	return esi.FormatInt(whole) + "." + strconv.FormatInt(tenth, 10) + "%"
}

// nodeCosts is what an intermediate's gross need costs reacted (its
// inputs under the current choices plus job fees) and bought.
// buildStages lays the chain out as the Build Planner's decision map
// does: one column per depth, the target first. Each card prices the
// need it shows: what is left after stock and running jobs.
func (r *planRun) buildStages() chainmap.Map {
	p, v, g, target, plan, opt, pr, e, priced, choices := r.p, r.v, r.g, r.target, r.plan, r.opt, r.pr, r.ne, r.priced, r.choices
	runRuns, runEnd := r.runRuns, r.runEnd

	// Build parent/child edges among active nodes in the chain so each
	// card can name what it feeds (no-JS) and highlight its path on click.
	feedsMap := map[int64][]int64{}
	usesMap := map[int64][]int64{}
	for _, pid := range plan.Reacted {
		pn := plan.Nodes[pid]
		if pn == nil || pn.Formula == nil {
			continue
		}
		seenChild := map[int64]bool{}
		for _, m := range pn.Formula.Materials {
			if seenChild[m.TypeID] || plan.Nodes[m.TypeID] == nil {
				continue
			}
			seenChild[m.TypeID] = true
			usesMap[pid] = append(usesMap[pid], m.TypeID)
			feedsMap[m.TypeID] = append(feedsMap[m.TypeID], pid)
		}
	}
	for id := range feedsMap {
		sort.Slice(feedsMap[id], func(i, j int) bool { return g.name(feedsMap[id][i]) < g.name(feedsMap[id][j]) })
	}
	for id := range usesMap {
		sort.Slice(usesMap[id], func(i, j int) bool { return g.name(usesMap[id][i]) < g.name(usesMap[id][j]) })
	}

	byDepth := map[int][]int64{}
	deepest := 0
	for _, id := range append(append([]int64{}, plan.Reacted...), plan.Bought...) {
		d := plan.Nodes[id].Depth
		byDepth[d] = append(byDepth[d], id)
		deepest = max(deepest, d)
	}

	hasReactAt := map[int]bool{}
	for d := 0; d <= deepest; d++ {
		for _, id := range byDepth[d] {
			n := plan.Nodes[id]
			if id == target || n.Reactable {
				hasReactAt[d] = true
				break
			}
		}
	}
	stepNum := map[int]int{}
	step := 0
	for d := deepest; d >= 0; d-- {
		if hasReactAt[d] {
			step++
			stepNum[d] = step
		}
	}

	type rawCard struct {
		card chainmap.Card
		cost float64
	}
	var out []chainmap.Stage
	parentPos := map[int64]int{}
	for d := 0; d <= deepest; d++ {
		col := chainmap.Stage{Depth: d}
		cats := map[reactionplan.Category]bool{}
		raw := false
		group := map[int64]int{}
		var cards []rawCard
		for _, id := range byDepth[d] {
			n := plan.Nodes[id]
			c := chainmap.Card{TypeID: id, Name: g.name(id), Chip: "BUY", Tone: "buy", BarTone: "buy"}
			costVal := math.NaN()
			have := false
			if n.Category != "" {
				c.CatKey = string(n.Category)
			}
			var facts []string
			switch {
			case id == target:
				c.Chip, c.Tone, c.BarTone = "REACT", "build", ""
				if priced {
					costVal = e.InputCost + e.JobFees
				}
				facts = append(facts, "x"+esi.FormatInt(n.Need)+" in "+plural(int(plan.TargetRuns), "run"))
				toStart := plural(int(n.Runs), "run") + " to start"
				if priced && n.Runs > 0 {
					toStart += ", revenue " + isk(e.Revenue)
				}
				facts = append(facts, toStart)
				have = n.Runs == 0
				group[id] = 0
			case n.Reactable:
				cats[n.Category] = true
				left := *n
				left.Need = max(0, n.Need-n.FromStock-n.FromRunning)
				reactCost, buyCost := nodeCosts(g, id, &left, opt, pr)
				facts = append(facts, "need "+esi.FormatInt(n.Need))
				over := cloneOverrides(choices.Override)
				if n.Formula != nil {
					c.Chip, c.Tone, c.BarTone, costVal = "REACT", "build", "", reactCost
					have = n.Runs == 0
					if n.Runs > 0 {
						facts = append(facts, plural(int(n.Runs), "run"))
					}
					if n.Excess > 0 {
						facts = append(facts, "+"+esi.FormatInt(n.Excess)+" excess")
					}
					over[id], c.ToggleTo = false, "Buy"
				} else {
					costVal = buyCost
					have = n.ToBuy == 0
					over[id], c.ToggleTo = true, "React"
				}
				if n.FromStock > 0 {
					facts = append(facts, esi.FormatInt(n.FromStock)+" in stock")
				}
				if !math.IsNaN(reactCost) && !math.IsNaN(buyCost) {
					if buyCost < reactCost {
						facts = append(facts, "buying saves "+isk(reactCost-buyCost))
					} else if reactCost < buyCost {
						facts = append(facts, "reacting saves "+isk(buyCost-reactCost))
					}
				}
				c.ToggleHref = p.planHref(v, map[string]string{"o": encodeOverrides(over), "optimize": ""})
				group[id] = 1
			default:
				raw = true
				if n.Need > 0 {
					if price := pr.Input[id]; price > 0 {
						costVal = float64(n.ToBuy) * price * (1 + pr.InputBroker)
					}
				}
				facts = append(facts, "need "+esi.FormatInt(n.Need))
				if n.FromStock > 0 {
					facts = append(facts, esi.FormatInt(n.FromStock)+" in stock")
				}
				if n.Unsupported {
					facts = append(facts, "exact fit unsupported")
				}
				have = n.ToBuy == 0
				group[id] = 2
			}
			if have {
				c.Tone = "have"
			}
			if r := runRuns[id]; r > 0 {
				c.Flag = "RUNNING"
				left := plural(int(r), "run") + " running"
				if l := time.Until(runEnd[id]); l > 0 {
					left += ", " + dur(int64(l.Seconds())) + " left"
				}
				facts = append(facts, left)
			}
			if parents := feedsMap[id]; len(parents) > 0 && id != target {
				var pnames []string
				for idx, pid := range parents {
					if idx < 2 {
						pnames = append(pnames, g.name(pid))
					}
				}
				c.Note = "Feeds " + strings.Join(pnames, ", ")
				if len(parents) > 2 {
					c.Note += " (+" + strconv.Itoa(len(parents)-2) + ")"
				}
				c.FeedsIDs = joinIDs(parents)
			}
			if kids := usesMap[id]; len(kids) > 0 {
				c.UsesIDs = joinIDs(kids)
			}
			c.Cost = "-"
			switch {
			case have:
				c.Cost = "Covered"
			case !math.IsNaN(costVal):
				c.Cost = isk(costVal)
			}
			c.Meta = strings.Join(facts, " · ")
			cards = append(cards, rawCard{card: c, cost: costVal})
		}
		primaryParent := func(id int64) int {
			best := 1 << 30
			for _, pid := range feedsMap[id] {
				if pos, ok := parentPos[pid]; ok && pos < best {
					best = pos
				}
			}
			return best
		}
		sort.SliceStable(cards, func(i, j int) bool {
			a, b := cards[i], cards[j]
			if d > 0 {
				pa, pb := primaryParent(a.card.TypeID), primaryParent(b.card.TypeID)
				if pa != pb {
					return pa < pb
				}
			}
			if group[a.card.TypeID] != group[b.card.TypeID] {
				return group[a.card.TypeID] < group[b.card.TypeID]
			}
			return nanLow(a.cost) > nanLow(b.cost)
		})
		for idx, c := range cards {
			parentPos[c.card.TypeID] = idx
		}
		top := 0.0
		for _, c := range cards {
			top = math.Max(top, nanLow(c.cost))
		}
		for i := range cards {
			w := 0.0
			if top > 0 {
				w = math.Max(0, nanLow(cards[i].cost)) / top * 100
			}
			cards[i].card.W = strconv.FormatFloat(w, 'f', 1, 64)
			col.Cards = append(col.Cards, cards[i].card)
		}
		prefix := ""
		if sn := stepNum[d]; sn > 0 {
			prefix = "Step " + strconv.Itoa(sn) + ": "
		}
		switch {
		case d == 0:
			col.Label = prefix + "Target"
		default:
			var names []string
			for _, c := range reactionplan.Categories {
				if cats[c] {
					names = append(names, c.Label())
				}
			}
			switch {
			case len(names) > 0 && raw:
				col.Label = prefix + strings.Join(names, ", ") + " and materials"
			case len(names) > 0:
				col.Label = prefix + strings.Join(names, ", ")
			default:
				col.Label = "Raw materials"
			}
		}
		col.Dense = len(col.Cards) > 8
		out = append(out, col)
	}
	return chainmap.Map{Interactive: true, Stages: out}
}

func nanLow(v float64) float64 {
	if math.IsNaN(v) {
		return -1
	}
	return v
}

func nodeCosts(g *graph, id int64, n *reactionplan.Node, opt reactionplan.Options, pr reactionplan.Pricing) (react, buy float64) {
	react, buy = math.NaN(), math.NaN()
	if n == nil || n.Need <= 0 {
		return
	}
	if price := pr.Input[id]; price > 0 {
		buy = float64(n.Need) * price * (1 + pr.InputBroker)
	}
	f := g.book[id]
	if f == nil {
		return
	}
	runs := (n.Need + f.ProductQuantity - 1) / f.ProductQuantity
	sub, err := reactionplan.Build(g.book, id, runs, opt)
	if err != nil {
		return
	}
	e := reactionplan.Price(sub, opt.Facility, pr)
	if len(e.Missing) == 0 || (len(e.Missing) == 1 && e.Missing[0] == id) {
		react = e.InputCost + e.JobFees
	}
	return
}

// optimize picks React or Buy for every intermediate under the target,
// deepest first, so each choice prices its inputs at their own best.
func optimize(g *graph, target int64, opt reactionplan.Options, pr reactionplan.Pricing) reactionplan.Choices {
	all := opt
	all.Choices = reactionplan.Choices{}
	full, err := reactionplan.Build(g.book, target, 1, all)
	if err != nil {
		return opt.Choices
	}
	ids := make([]int64, 0, len(full.Reacted))
	for _, id := range full.Reacted {
		if id != target {
			ids = append(ids, id)
		}
	}
	sort.SliceStable(ids, func(i, j int) bool { return full.Nodes[ids[i]].Depth > full.Nodes[ids[j]].Depth })
	choices := reactionplan.Choices{Override: map[int64]bool{}}
	for _, id := range ids {
		f := g.book[id]
		o := opt
		o.Choices = choices
		sub, err := reactionplan.Build(g.book, id, 1, o)
		if err != nil {
			continue
		}
		e := reactionplan.Price(sub, opt.Facility, pr)
		unitReact := (e.InputCost + e.JobFees) / float64(f.ProductQuantity)
		price := pr.Input[id] * (1 + pr.InputBroker)
		switch {
		case len(e.Missing) > 0 && !(len(e.Missing) == 1 && e.Missing[0] == id):
			choices.Override[id] = false
		case price <= 0:
			choices.Override[id] = true
		default:
			choices.Override[id] = unitReact <= price
		}
	}
	return choices
}

// parseStock reads pasted inventory lines ("Name<tab>Qty...", "Name
// Qty" or "Qty x Name") into units per reaction type. unknown counts
// lines that named nothing the formulas use.
func parseStock(g *graph, text string) (map[int64]int64, int) {
	out := map[int64]int64{}
	unknown := 0
	for _, line := range strings.Split(text, "\n") {
		line = strings.TrimSpace(line)
		if line == "" {
			continue
		}
		name, qty := "", int64(0)
		if parts := strings.Split(line, "\t"); len(parts) >= 2 {
			name = strings.TrimSpace(parts[0])
			qty = parseQty(parts[1])
		} else if i := strings.LastIndexByte(line, ' '); i > 0 {
			name, qty = strings.TrimSpace(line[:i]), parseQty(line[i+1:])
			if qty == 0 {
				if j := strings.Index(line, " x "); j > 0 {
					qty, name = parseQty(line[:j]), strings.TrimSpace(line[j+3:])
				}
			}
		}
		id, ok := g.byName[strings.ToLower(name)]
		if !ok || qty <= 0 {
			unknown++
			continue
		}
		out[id] += qty
	}
	return out, unknown
}

func parseQty(s string) int64 {
	s = strings.NewReplacer(",", "", ".", "", " ", "", " ", "").Replace(strings.TrimSpace(s))
	n, err := strconv.ParseInt(s, 10, 64)
	if err != nil || n < 0 {
		return 0
	}
	return n
}

// planHref links to the planner with the current planner fields and
// the given changes.
func (p *pageCtx) planHref(v *plannerView, set map[string]string) string {
	m := map[string]string{
		"target": itoa(v.TargetID), "mode": v.Mode, "runs": v.RunsText, "slots": v.SlotsText, "days": v.DaysText,
		"maxjob": p.q.Get("maxjob"), "minsplit": p.q.Get("minsplit"), "stages": p.q.Get("stages"), "sub": p.q.Get("sub"), "hangar": p.q.Get("hangar"),
		"buy": v.BuyCats, "o": v.Overrides, "sched": p.q.Get("sched"), "tab": p.q.Get("tab"),
	}
	for k, val := range set {
		m[k] = val
	}
	return p.href(plannerPath, m)
}

func joinIDs(ids []int64) string {
	parts := make([]string, len(ids))
	for i, id := range ids {
		parts[i] = strconv.FormatInt(id, 10)
	}
	return strings.Join(parts, ",")
}

func (r *planRun) buildSummary() {
	p, v := r.p, r.v
	var parts []string
	parts = append(parts, p.Facility.Label)
	if v.Mode == "fill" {
		parts = append(parts, "fill "+plural(r.slots, "slot")+" for "+v.DaysText+"d")
	} else {
		parts = append(parts, plural(int(r.runs), "run")+" on "+plural(r.slots, "slot"))
	}
	for _, c := range v.MaxJobs {
		if c.On {
			if c.Key == "0" {
				parts = append(parts, "no job cap")
			} else {
				parts = append(parts, c.Key+"h jobs")
			}
			break
		}
	}
	inLbl := "Sell"
	if p.InBasis == "bid" {
		inLbl = "Buy"
	}
	outLbl := "Sell"
	switch p.OutBasis {
	case "bid":
		outLbl = "Buy"
	case "mark":
		outLbl = "Est"
	}
	parts = append(parts, inLbl+" to "+outLbl+" ("+p.regionName+")")
	if p.Haul > 0 {
		parts = append(parts, p.HaulText+" ISK/m³ haul")
	}
	v.SettingsSummary = strings.Join(parts, " · ")
	v.EditHref = p.planHref(v, map[string]string{"edit": "1"}) + "#rx-settings"
	v.CSVHref = p.planHref(v, map[string]string{"format": "csv", "tab": ""})
	switch p.q.Get("tab") {
	case "sched", "shop", "jobs":
		v.Tab = p.q.Get("tab")
	default:
		v.Tab = "chain"
	}
	v.TabChainHref = p.planHref(v, map[string]string{"tab": ""})
	v.TabSchedHref = p.planHref(v, map[string]string{"tab": "sched"})
	v.TabShopHref = p.planHref(v, map[string]string{"tab": "shop"})
	v.TabJobsHref = p.planHref(v, map[string]string{"tab": "jobs"})
}

func (r *planRun) buildSkillCheck() {
	p, g, v := r.p, r.g, r.v
	need := 0
	for _, id := range r.plan.Reacted {
		if lv := g.reqLevel[id]; lv > need {
			need = lv
		}
	}
	if need == 0 && len(r.plan.Reacted) > 0 {
		need = 1
	}
	if need == 0 {
		return
	}
	sc := &skillCheck{Heading: "Reaction skills."}
	if !r.signedIn {
		sc.Note = "Sign in to check your pilots' Reactions skill (this chain needs Reactions " + esi.RomanLevel(need) + ")."
		v.SkillCheck = sc
		return
	}
	best := 0
	skillsSeen := 0
	var ready []string
	for _, c := range p.Chars {
		if !c.Skills {
			continue
		}
		skillsSeen++
		if c.Level > best {
			best = c.Level
		}
		if c.Level >= need {
			ready = append(ready, c.Name)
		}
	}
	if skillsSeen == 0 {
		sc.Note = "Skills not synced yet for your selected pilots (chain needs Reactions " + esi.RomanLevel(need) + ")."
		v.SkillCheck = sc
		return
	}
	sc.Known = true
	if len(ready) > 0 {
		sc.CanRun = true
		if len(p.Chars) == 1 {
			sc.Tip = "All skills covered: Reactions " + esi.RomanLevel(best) + " trained (chain needs " + esi.RomanLevel(need) + ")."
		} else {
			sc.Tip = strconv.Itoa(len(ready)) + " of " + strconv.Itoa(skillsSeen) + " pilots meet Reactions " + esi.RomanLevel(need) + " (" + strings.Join(ready, ", ") + ")."
		}
	} else {
		sc.Note = "Selected pilots cannot start every step in this chain."
		sc.Lines = []string{"Reactions: trained " + esi.RomanLevel(best) + " / needs " + esi.RomanLevel(need)}
	}
	v.SkillCheck = sc
}

func (r *planRun) buildBreakdown(d db.ListReactionDemandRow, hasDemand bool) *profitBreakdown {
	p, e := r.p, r.e
	tone := "good"
	if e.NetProfit < 0 {
		tone = "bad"
	}
	b := &profitBreakdown{
		Revenue:     isk(e.Revenue),
		Inputs:      isk(e.InputCost),
		JobFees:     isk(e.JobFees),
		Hauling:     isk(e.Hauling),
		SalesFees:   isk(e.SalesFees),
		NetProfit:   isk(e.NetProfit) + " ISK",
		NetMargin:   signedPct(e.NetMarginPct),
		ExcessValue: isk(e.ExcessValue),
		Tone:        tone,
		HasHauling:  e.Hauling > 0,
		HasExcess:   e.ExcessValue > 0,
	}
	totalCost := e.InputCost + e.JobFees + e.Hauling + e.SalesFees
	base := math.Max(e.Revenue, totalCost)
	if base > 0 {
		addSeg := func(label string, val float64, cls string) {
			if val <= 0 {
				return
			}
			pVal := val / base * 100
			b.Bars = append(b.Bars, breakdownSeg{
				Label: label,
				Value: isk(val),
				Pct:   pct(pVal, 1),
				W:     strconv.FormatFloat(pVal, 'f', 2, 64),
				Cls:   cls,
			})
		}
		addSeg("Inputs", e.InputCost, "rx-seg-in")
		addSeg("Job fees", e.JobFees, "rx-seg-fee")
		addSeg("Hauling", e.Hauling, "rx-seg-haul")
		addSeg("Broker & tax", e.SalesFees, "rx-seg-tax")
		if e.NetProfit > 0 {
			addSeg("Net profit", e.NetProfit, "rx-seg-profit")
		}
	}
	makeScenario := func(label string, unit float64, feeRate float64, note string, active bool) {
		if unit <= 0 || e.OutputUnits <= 0 {
			return
		}
		rev := float64(e.OutputUnits) * unit
		sFees := rev * feeRate
		net := rev - sFees - e.InputCost - e.JobFees - e.Hauling
		netProceeds := rev - sFees
		mPct := 0.0
		if netProceeds > 0 {
			mPct = net / netProceeds * 100
		}
		st := "good"
		if net < 0 {
			st = "bad"
		}
		b.Scenarios = append(b.Scenarios, saleScenario{
			Label:     label,
			UnitPrice: isk(unit),
			Revenue:   isk(rev),
			NetProfit: isk(net) + " ISK",
			Margin:    signedPct(mPct),
			Note:      note,
			Tone:      st,
			Active:    active,
		})
	}
	ip := r.prices[r.target]
	selLabel := "Best Sell (sell order)"
	selFee := p.broker + p.salesTax
	switch p.OutBasis {
	case "bid":
		selLabel = "Instant sale to buy orders"
		selFee = p.salesTax
	case "mark":
		selLabel = "Estimated value"
	}
	makeScenario(selLabel, r.pr.Output[r.target], selFee, "Current setting", true)
	if hasDemand && d.TradedAvg7d > 0 {
		daysNote := ""
		if d.AvgVol7d > 0 {
			days := float64(e.OutputUnits) / d.AvgVol7d
			daysNote = "~" + strconv.FormatFloat(days, 'f', 1, 64) + "d at 7d volume"
		}
		makeScenario("VWAP (7d)", d.TradedAvg7d, p.broker+p.salesTax, daysNote, false)
	}
	if p.OutBasis != "ask" && ip.Ask > 0 {
		makeScenario("Best Sell (sell order)", ip.Ask, p.broker+p.salesTax, "Listed sell order", false)
	}
	if p.OutBasis != "bid" && ip.Bid > 0 {
		makeScenario("Instant sale (Best Buy)", ip.Bid, p.salesTax, "No broker fee", false)
	}
	return b
}

type schedJobSpec struct {
	name    string
	catKey  string
	depth   int
	runs    int64
	seconds int64
}

func (r *planRun) buildTimeline() {
	p, g, v, plan := r.p, r.g, r.v, r.plan
	byDepth := map[int][]schedJobSpec{}
	maxDepth := 0
	for _, id := range plan.Reacted {
		n := plan.Nodes[id]
		if n.Runs <= 0 {
			continue
		}
		if n.Depth > maxDepth {
			maxDepth = n.Depth
		}
		for _, j := range n.Jobs {
			for range j.Count {
				byDepth[n.Depth] = append(byDepth[n.Depth], schedJobSpec{
					name: g.name(id), catKey: string(n.Category), depth: n.Depth, runs: j.Runs, seconds: j.Seconds,
				})
			}
		}
	}
	for d := range byDepth {
		sort.SliceStable(byDepth[d], func(i, j int) bool {
			if byDepth[d][i].seconds != byDepth[d][j].seconds {
				return byDepth[d][i].seconds > byDepth[d][j].seconds
			}
			return byDepth[d][i].name < byDepth[d][j].name
		})
	}

	type placedBar struct {
		spec  schedJobSpec
		start int64
		end   int64
	}
	type track struct {
		laneIdx int
		freeAt  int64
		bars    []placedBar
	}
	type laneMeta struct {
		name string
		sub  string
	}
	var lanes []laneMeta
	var tracks []track
	if r.signedIn {
		for _, c := range p.Chars {
			if c.Free <= 0 {
				continue
			}
			li := len(lanes)
			lanes = append(lanes, laneMeta{name: c.Name, sub: plural(c.Free, "slot")})
			for range c.Free {
				tracks = append(tracks, track{laneIdx: li})
			}
		}
	}
	if len(tracks) < r.slots {
		extra := r.slots - len(tracks)
		if extra > 24 {
			extra = 24
		}
		li := len(lanes)
		name := "Refinery slots"
		if len(lanes) > 0 {
			name = "Additional slots"
		}
		lanes = append(lanes, laneMeta{name: name, sub: plural(extra, "slot")})
		for range extra {
			tracks = append(tracks, track{laneIdx: li})
		}
	}
	if len(tracks) == 0 {
		return
	}

	stageStart := int64(0)
	makespan := int64(0)
	for d := maxDepth; d >= 0; d-- {
		jobs := byDepth[d]
		if len(jobs) == 0 {
			continue
		}
		stageEnd := stageStart
		for _, jb := range jobs {
			best := 0
			for i := 1; i < len(tracks); i++ {
				if tracks[i].freeAt < tracks[best].freeAt {
					best = i
				}
			}
			st := tracks[best].freeAt
			if r.stages == reactionplan.InOrder && st < stageStart {
				st = stageStart
			}
			en := st + jb.seconds
			tracks[best].freeAt = en
			tracks[best].bars = append(tracks[best].bars, placedBar{spec: jb, start: st, end: en})
			if en > stageEnd {
				stageEnd = en
			}
			if en > makespan {
				makespan = en
			}
		}
		if r.stages == reactionplan.InOrder {
			stageStart = stageEnd
		}
	}
	if makespan <= 0 {
		return
	}

	tl := &ganttTimeline{TotalText: dur(makespan)}
	for i := 0; i <= 4; i++ {
		frac := float64(i) / 4.0
		sec := int64(math.Round(float64(makespan) * frac))
		lbl := "0h"
		if sec > 0 {
			lbl = dur(sec)
		}
		tl.Ticks = append(tl.Ticks, ganttTick{
			Label: lbl,
			Left:  strconv.FormatFloat(frac*100, 'f', 1, 64),
		})
	}
	for li, lm := range lanes {
		gl := ganttLane{Name: lm.name, Sub: lm.sub}
		for _, tr := range tracks {
			if tr.laneIdx != li || len(tr.bars) == 0 {
				continue
			}
			var gr ganttRow
			for _, b := range tr.bars {
				leftPct := float64(b.start) / float64(makespan) * 100
				wPct := float64(b.end-b.start) / float64(makespan) * 100
				if wPct < 1.5 {
					wPct = 1.5
				}
				if leftPct+wPct > 100 {
					wPct = math.Max(1.0, 100-leftPct)
				}
				gr.Bars = append(gr.Bars, ganttBar{
					Name:   b.spec.name,
					CatKey: b.spec.catKey,
					Runs:   plural(int(b.spec.runs), "run"),
					Dur:    dur(b.spec.seconds),
					Left:   strconv.FormatFloat(leftPct, 'f', 2, 64),
					W:      strconv.FormatFloat(wPct, 'f', 2, 64),
					Title:  b.spec.name + " (" + plural(int(b.spec.runs), "run") + ", " + dur(b.spec.seconds) + "): " + dur(b.start) + " to " + dur(b.end),
				})
			}
			gl.Rows = append(gl.Rows, gr)
		}
		if len(gl.Rows) > 0 {
			tl.Lanes = append(tl.Lanes, gl)
		}
	}
	if len(tl.Lanes) > 0 {
		v.Timeline = tl
	}
}

func encodeOverrides(m map[int64]bool) string {
	var parts []string
	for _, id := range sortedIDs(m) {
		side := "b"
		if m[id] {
			side = "r"
		}
		parts = append(parts, itoa(id)+":"+side)
	}
	return strings.Join(parts, ",")
}

func encodeCats(m map[reactionplan.Category]bool) string {
	var parts []string
	for _, c := range reactionplan.Categories {
		if m[c] {
			parts = append(parts, string(c))
		}
	}
	return strings.Join(parts, ",")
}

func cloneCats(m map[reactionplan.Category]bool) map[reactionplan.Category]bool {
	out := make(map[reactionplan.Category]bool, len(m))
	for k, v := range m {
		out[k] = v
	}
	return out
}

func cloneOverrides(m map[int64]bool) map[int64]bool {
	out := make(map[int64]bool, len(m))
	for k, v := range m {
		out[k] = v
	}
	return out
}

// withoutCat drops the overrides on a family, so its React all or Buy
// all applies to every product in it.
func withoutCat(g *graph, m map[int64]bool, c reactionplan.Category) map[int64]bool {
	out := make(map[int64]bool, len(m))
	for k, v := range m {
		if f := g.book[k]; f != nil && f.Category == c {
			continue
		}
		out[k] = v
	}
	return out
}

func valueOrGap(units, price float64) string {
	if price <= 0 {
		return "-"
	}
	return isk(units * price)
}

func plural(n int, word string) string {
	s := esi.FormatInt(int64(n)) + " " + word
	if n != 1 {
		s += "s"
	}
	return s
}
