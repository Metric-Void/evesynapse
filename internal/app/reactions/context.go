package reactions

import (
	"context"
	"fmt"
	"net/url"
	"sort"
	"strconv"
	"strings"
	"time"

	"evesynapse/internal/app/industryfac"
	"evesynapse/internal/app/module"
	db "evesynapse/internal/db/sqlc"
	"evesynapse/internal/esi"
	"evesynapse/internal/humanize"
	"evesynapse/internal/pricing"
	"evesynapse/internal/reactionplan"
)

// Region and activity defaults.
const (
	forgeRegionID   int64 = 10000002
	reactionCostKey       = "reaction"
)

// The query parameters every Reactions page carries, so a pick on one
// tab holds on the others.
var carriedParams = []string{"scope", "fac", "in", "out", "haul", "rx", "region"}

// charSlots is one selected character's reaction slots and jobs.
type charSlots struct {
	ID       int64
	Name     string
	Max      int
	Running  int
	Free     int
	Level    int // Reactions skill
	Skills   bool
	Jobs     []runningJob
	JobsSeen bool
}

// runningJob is one active reaction job.
type runningJob struct {
	CharacterID int64
	CharName    string
	ProductID   int64
	Runs        int64
	End         time.Time
	Paused      bool
}

// facilityOption is one pick in the facility selector.
type facilityOption struct {
	Key      string // p:<preset>, c:<structure id>, s:<saved id>
	Group    string // Presets, Corp refineries, Saved
	Label    string
	Fac      reactionplan.Facility
	System   string
	SCIKnown bool
	SCINote  string
	Selected bool
	Warn     string
	Note     string
	SaveHref string
	SavedID  int64
	ExactFit bool
}

func hullName(id int64) string {
	return industryfac.HullName(id)
}

// pageCtx is one render's shared state: the viewer, their characters
// and slots, the facility, the price basis and the fee rates.
type pageCtx struct {
	deps     module.Deps
	g        *graph
	q        url.Values
	userID   int64
	prefs    db.UserReactionPref
	hasPrefs bool
	Path     string
	Scope    string
	Selector *module.ScopeSelector
	Chars    []charSlots

	SlotsFree    int
	SlotsMax     int
	SlotsRunning int
	JobNotes     []string

	Facilities []facilityOption
	refineries []industryfac.Option
	Facility   facilityOption
	FacSummary string
	exact      *exactReactionFacility

	RegionID   int64
	Regions    []module.NamedChoice
	regionName string

	InBasis   string // ask | bid
	OutBasis  string // ask | bid | mark
	Haul      float64
	HaulText  string
	Level     int
	LevelSet  bool
	LevelNote string
	Levels    []int

	broker, salesTax float64
	ratesEstimated   bool
}

// newPageCtx resolves everything the three pages share.
func newPageCtx(ctx context.Context, deps module.Deps, q url.Values, path string) *pageCtx {
	p := &pageCtx{deps: deps, g: loadGraph(ctx, deps), q: q, userID: deps.UserID(ctx), Path: path, Scope: q.Get("scope"), Levels: []int{5, 4, 3, 2, 1, 0}}
	if p.userID > 0 {
		if pref, err := deps.DB().GetUserReactionPrefs(ctx, p.userID); err == nil {
			p.prefs, p.hasPrefs = pref, true
		}
	}
	pricer := deps.TradePricer(ctx, q, path)
	p.Selector = pricer.ScopeControl()
	p.loadChars(ctx)

	p.RegionID = forgeRegionID
	wantRegion := int64(0)
	if q.Has("region") {
		wantRegion, _ = strconv.ParseInt(q.Get("region"), 10, 64)
	} else if p.hasPrefs && p.prefs.RegionID > 0 {
		wantRegion = p.prefs.RegionID
	}
	if wantRegion > 0 {
		for _, r := range deps.MarketRegions() {
			if r.ID == wantRegion {
				p.RegionID = wantRegion
			}
		}
	}
	for _, r := range deps.MarketRegions() {
		p.Regions = append(p.Regions, module.NamedChoice{ID: r.ID, Name: r.Name, Selected: r.ID == p.RegionID})
		if r.ID == p.RegionID {
			p.regionName = r.Name
		}
	}
	if p.regionName == "" {
		p.regionName = "The Forge"
	}
	if station, ok := deps.MarketHubStation(p.RegionID); ok {
		p.broker, p.salesTax, p.ratesEstimated = pricer.Rates(ctx, station)
	}

	p.InBasis = "ask"
	inVal := q.Get("in")
	if !q.Has("in") && p.hasPrefs && p.prefs.InBasis != "" {
		inVal = p.prefs.InBasis
	}
	if inVal == "bid" {
		p.InBasis = "bid"
	}
	// The output sells on a sell order at the best Ask unless the
	// reader picks the instant sale (Bid) or the Mark.
	p.OutBasis = "ask"
	outVal := q.Get("out")
	if !q.Has("out") && p.hasPrefs && p.prefs.OutBasis != "" {
		outVal = p.prefs.OutBasis
	}
	switch outVal {
	case "mark", "bid":
		p.OutBasis = outVal
	}
	if q.Has("haul") {
		if v, err := strconv.ParseFloat(strings.TrimSpace(q.Get("haul")), 64); err == nil && v > 0 && v < 1e6 {
			p.Haul = v
			p.HaulText = strconv.FormatFloat(v, 'f', -1, 64)
		}
	} else if p.hasPrefs && p.prefs.HaulIskM3 > 0 && p.prefs.HaulIskM3 < 1e6 {
		p.Haul = p.prefs.HaulIskM3
		p.HaulText = strconv.FormatFloat(p.Haul, 'f', -1, 64)
	}

	p.Level = 5
	p.LevelNote = "Reactions V assumed"
	rxSet := false
	rxVal := -1
	if q.Has("rx") {
		if n, err := strconv.Atoi(q.Get("rx")); err == nil && n >= 0 && n <= 5 {
			rxVal, rxSet = n, true
		}
	} else if p.hasPrefs && p.prefs.RxLevel >= 0 && p.prefs.RxLevel <= 5 {
		rxVal, rxSet = int(p.prefs.RxLevel), true
	}
	if rxSet {
		p.Level, p.LevelSet = rxVal, true
		p.LevelNote = "Reactions " + roman(rxVal)
	} else {
		best, seen := 0, false
		for _, c := range p.Chars {
			if c.Skills {
				seen = true
				best = max(best, c.Level)
			}
		}
		if seen {
			p.Level = best
			p.LevelNote = "Reactions " + roman(best) + " (best of your pilots)"
		}
	}
	p.loadFacilities(ctx)
	return p
}

func roman(n int) string {
	return [...]string{"0", "I", "II", "III", "IV", "V"}[max(0, min(5, n))]
}

// loadChars reads the selected characters' reaction skills and jobs
// from their stored snapshots.
func (p *pageCtx) loadChars(ctx context.Context) {
	if p.userID == 0 || p.Selector == nil {
		return
	}
	chars, err := p.deps.DB().ListCharactersByUser(ctx, p.userID)
	if err != nil {
		return
	}
	picked := map[int64]bool{}
	for _, c := range p.Selector.Chars {
		if p.Selector.All || c.Checked {
			picked[c.ID] = true
		}
	}
	ids := make([]int64, 0, len(picked))
	for _, ch := range chars {
		if picked[ch.CharacterID] {
			ids = append(ids, ch.CharacterID)
		}
	}
	jobState := p.deps.IndustryJobs(ctx, ids)
	p.JobNotes = jobState.Notes
	for _, ch := range chars {
		if !picked[ch.CharacterID] {
			continue
		}
		cs := charSlots{ID: ch.CharacterID, Name: ch.Name, Max: 1}
		var skills esi.Skills
		if p.deps.LoadCorpSnapshot(ctx, ch.CharacterID, esi.SnapSkills, &skills) {
			cs.Skills = true
			mass, adv := 0, 0
			for _, s := range skills.Skills {
				switch s.SkillID {
				case reactionplan.ReactionsSkill:
					cs.Level = s.TrainedSkillLevel
				case reactionplan.MassReactionsSkill:
					mass = s.TrainedSkillLevel
				case reactionplan.AdvancedMassReactionSkill:
					adv = s.TrainedSkillLevel
				}
			}
			cs.Max = reactionplan.Slots(mass, adv)
		}
		cs.JobsSeen = jobState.Loaded[ch.CharacterID]
		for _, j := range jobState.ByCharacter[ch.CharacterID] {
			if (j.ActivityID != 9 && j.ActivityID != 11) || j.InstallerID != ch.CharacterID {
				continue
			}
			if !j.OccupiesSlot() {
				continue
			}
			// A finished or explicitly ready job stays in its slot
			// until delivery; the output is not in a hangar yet.
			end, _ := time.Parse(time.RFC3339, j.EndDate)
			cs.Running++
			cs.Jobs = append(cs.Jobs, runningJob{CharacterID: ch.CharacterID, CharName: ch.Name, ProductID: j.ProductTypeID, Runs: j.Runs, End: end, Paused: j.Status == "paused"})
		}
		cs.Free = max(0, cs.Max-cs.Running)
		p.Chars = append(p.Chars, cs)
		p.SlotsFree += cs.Free
		p.SlotsMax += cs.Max
		p.SlotsRunning += cs.Running
	}
}

// loadFacilities builds the facility selector from the shared
// structures: saved refineries (including exact fits), then the presets.
func (p *pageCtx) loadFacilities(ctx context.Context) {
	ids := make([]int64, 0, len(p.Chars))
	for _, c := range p.Chars {
		ids = append(ids, c.ID)
	}
	for _, o := range industryfac.ProductRefineries(ctx, p.deps, p.userID, ids) {
		fo := facilityOption{Key: o.Key, Group: o.Group, Label: o.Label, Fac: o.Fac, System: o.System,
			SCIKnown: o.SCIKnown, SCINote: o.SCINote, Warn: o.Warn, SavedID: o.SavedID, ExactFit: o.ExactFit}
		if o.Group == industryfac.GroupCorp && !o.RigsKnown {
			fo.Note = "Rigs are not on file: EVE's corporation structure list does not include fittings. Save it in My Structures with its rigs and tax."
			fo.SaveHref = p.href(structuresPath, map[string]string{"corp": itoa(o.StructureID)}) + "#st-form"
		}
		p.Facilities = append(p.Facilities, fo)
		p.refineries = append(p.refineries, o)
	}
	if len(p.Facilities) == 0 {
		return
	}
	facKey := p.q.Get("fac")
	if !p.q.Has("fac") && p.hasPrefs && p.prefs.Facility != "" {
		facKey = p.prefs.Facility
	}
	pick := industryfac.Pick(p.refineries, facKey)
	p.Facilities[pick].Selected = true
	p.Facility = p.Facilities[pick]
	f := p.Facility.Fac
	sci := "SCI not on file"
	if p.Facility.SCIKnown {
		sci = "SCI " + pct(f.SCI*100, 2)
	}
	if p.Facility.ExactFit && p.Facility.SavedID > 0 {
		p.FacSummary = fmt.Sprintf("%s (%s) · Exact rig fit: product-specific factors · %s + Tax %s + 4%% SCC",
			hullName(f.Hull), f.Band.Label(), sci, pct(f.Tax*100, 2))
		p.Facility.Note = "Exact rig fit: material and time factors are resolved for each formula's product; unsupported products are omitted."
		p.exact = newExactReactionFacility(ctx, p.deps, p.userID, p.Facility.SavedID)
		return
	}
	p.FacSummary = fmt.Sprintf("%s (%s) · Mat %s · Time %s · %s + Tax %s + 4%% SCC",
		hullName(f.Hull), f.Band.Label(), pct(-(1-f.MaterialFactor())*100, 2), pct(-(1-f.TimeFactor(p.Level))*100, 1), sci, pct(f.Tax*100, 2))
}

// productFacility returns the exact factor resolver as a nil interface when
// the selected facility is legacy, so reactionplan keeps its tier path.
func (p *pageCtx) productFacility() reactionplan.ProductFacility {
	if p.exact == nil {
		return nil
	}
	return p.exact
}

func (p *pageCtx) closeExact() {
	if p.exact != nil {
		p.exact.Close()
	}
}

func (p *pageCtx) savePrefs(ctx context.Context, maxJob, stages, minSplit string, sub, hangar bool, includePlanner bool) {
	if p.userID <= 0 || p.q.Get("save") != "1" {
		return
	}
	rx := int32(-1)
	if p.LevelSet {
		rx = int32(p.Level)
	}
	params := db.UpsertUserReactionPrefsParams{
		UserID:     p.userID,
		Facility:   p.Facility.Key,
		RegionID:   p.RegionID,
		InBasis:    p.InBasis,
		OutBasis:   p.OutBasis,
		HaulIskM3:  p.Haul,
		RxLevel:    rx,
		MaxJob:     p.prefs.MaxJob,
		Stages:     p.prefs.Stages,
		MinSplit:   p.prefs.MinSplit,
		SubRunning: p.prefs.SubRunning,
		SubHangar:  p.prefs.SubHangar,
	}
	if !p.hasPrefs {
		params.SubRunning = true
		params.SubHangar = true
	}
	if includePlanner {
		params.MaxJob = maxJob
		params.Stages = stages
		params.MinSplit = minSplit
		params.SubRunning = sub
		params.SubHangar = hangar
	}
	_ = p.deps.DB().UpsertUserReactionPrefs(ctx, params)
}

// unitPrices picks each type's price on the chosen basis from the
// pricing engine. Inputs: Ask (the depth price of buying from sell
// orders) or Bid (the best buy order, placing your own). Output: Mark,
// Ask (the best sell order) or Bid (selling into buy orders). A price
// the engine cannot give is a gap.
func (p *pageCtx) unitPrices(ctx context.Context, ids []int64, outputs map[int64]bool) (in, out map[int64]float64, prices map[int64]pricing.ItemPrice) {
	in, out = map[int64]float64{}, map[int64]float64{}
	prices, err := reactionPrices(ctx, p.deps, p.RegionID, ids)
	if err != nil {
		return in, out, map[int64]pricing.ItemPrice{}
	}
	for id, ip := range prices {
		if ip.Source == "build_cost" || (ip.Source == "hub_microstructure" && p.RegionID != forgeRegionID) {
			continue
		}
		pick := func(v float64) float64 {
			if ip.NoMarket || v <= 0 {
				return ip.Mark
			}
			return v
		}
		if p.InBasis == "bid" {
			in[id] = pick(ip.BidBest)
		} else {
			in[id] = pick(ip.Ask)
		}
		if outputs[id] {
			switch p.OutBasis {
			case "ask":
				out[id] = pick(ip.AskBest)
			case "bid":
				out[id] = pick(ip.Bid)
			default:
				out[id] = ip.Mark
			}
		}
	}
	return in, out, prices
}

// pricing assembles the engine's price inputs for the chosen basis.
func (p *pageCtx) pricing(ctx context.Context, in, out map[int64]float64) reactionplan.Pricing {
	pr := reactionplan.Pricing{Input: in, Output: out, Volume: p.g.volumes, Adjusted: reactionAdjusted(ctx, p.deps, p.g), SalesTax: p.salesTax, ISKPerM3: p.Haul}
	if p.InBasis == "bid" {
		pr.InputBroker = p.broker
	}
	if p.OutBasis != "bid" {
		pr.OutputBroker = p.broker
	}
	return pr
}

// RunningHref opens the planner's installed jobs panel.
func (p *pageCtx) RunningHref() string { return p.href(plannerPath, nil) + "#rx-inst-h" }

// RegionName is the market the prices come from.
func (p *pageCtx) RegionName() string { return p.regionName }

// BasisLabel names the price basis in the top bar's terms.
// FeesNote states the fee rates the figures use.
func (p *pageCtx) FeesNote() string {
	s := "Broker fee " + pct(p.broker*100, 2) + ", sales tax " + pct(p.salesTax*100, 2)
	if p.ratesEstimated {
		s += " (estimated)"
	}
	return s
}

// href links to a Reactions page carrying the shared picks, with
// overrides ("" deletes a key).
func (p *pageCtx) href(path string, set map[string]string) string {
	v := url.Values{}
	for _, k := range carriedParams {
		if val := p.q.Get(k); val != "" {
			v.Set(k, val)
		}
	}
	for k, val := range set {
		if val == "" {
			v.Del(k)
		} else {
			v.Set(k, val)
		}
	}
	if len(v) == 0 {
		return path
	}
	return path + "?" + v.Encode()
}

// hiddenField is one carried pick as a hidden form field.
type hiddenField struct{ Name, Value string }

// Carried is the shared picks as hidden form fields, minus the keys a
// form sets itself.
func (p *pageCtx) Carried(skip ...string) []hiddenField {
	var out []hiddenField
	for _, k := range carriedParams {
		if val := p.q.Get(k); val != "" && !contains(skip, k) {
			out = append(out, hiddenField{k, val})
		}
	}
	return out
}

func contains(xs []string, s string) bool {
	for _, x := range xs {
		if x == s {
			return true
		}
	}
	return false
}

func itoa(n int64) string { return strconv.FormatInt(n, 10) }

// pct formats a percentage with digits decimals (never "-0.00%").
func pct(v float64, digits int) string {
	s := strconv.FormatFloat(v, 'f', digits, 64)
	if strings.Trim(s, "-0.") == "" {
		s = strings.TrimPrefix(s, "-")
	}
	return s + "%"
}

func isk(v float64) string { return humanize.ISKCompact(v) }

func dur(seconds int64) string {
	if seconds <= 0 {
		return "0m"
	}
	d := time.Duration(seconds) * time.Second
	days := int(d / (24 * time.Hour))
	h := int((d % (24 * time.Hour)) / time.Hour)
	m := int((d % time.Hour) / time.Minute)
	switch {
	case days > 0:
		return fmt.Sprintf("%dd %dh %dm", days, h, m)
	case h > 0:
		return fmt.Sprintf("%dh %dm", h, m)
	}
	return fmt.Sprintf("%dm", max(1, m))
}

// sortedIDs returns a map's keys in order.
func sortedIDs[V any](m map[int64]V) []int64 {
	out := make([]int64, 0, len(m))
	for id := range m {
		out = append(out, id)
	}
	sort.Slice(out, func(i, j int) bool { return out[i] < out[j] })
	return out
}
