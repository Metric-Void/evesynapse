package reactions

import (
	"context"
	"fmt"
	"net/url"
	"sort"
	"strconv"
	"strings"
	"time"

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
}

// preset is a built-in refinery when no structure is picked.
type preset struct {
	key  string
	hull int64
	rig  reactionplan.RigTier
	band reactionplan.Band
}

var presets = []preset{
	{"tatara-null", reactionplan.TataraTypeID, reactionplan.RigT2, reactionplan.Null},
	{"athanor-null", reactionplan.AthanorTypeID, reactionplan.RigT1, reactionplan.Null},
	{"tatara-low", reactionplan.TataraTypeID, reactionplan.RigT2, reactionplan.Low},
	{"athanor-low", reactionplan.AthanorTypeID, reactionplan.RigT1, reactionplan.Low},
	{"tatara-wh", reactionplan.TataraTypeID, reactionplan.RigT2, reactionplan.WH},
}

func hullName(id int64) string {
	switch id {
	case reactionplan.AthanorTypeID:
		return "Athanor"
	case reactionplan.TataraTypeID:
		return "Tatara"
	case raitaruTypeID:
		return "Raitaru"
	case azbelTypeID:
		return "Azbel"
	case sotiyoTypeID:
		return "Sotiyo"
	}
	return "Structure"
}

func rigLabel(r reactionplan.RigTier) string {
	switch r {
	case reactionplan.RigT1:
		return "T1"
	case reactionplan.RigT2:
		return "T2"
	}
	return "no"
}

// pageCtx is one render's shared state: the viewer, their characters
// and slots, the facility, the price basis and the fee rates.
type pageCtx struct {
	deps     module.Deps
	g        *graph
	q        url.Values
	userID   int64
	Path     string
	Scope    string
	Selector *module.ScopeSelector
	Chars    []charSlots

	SlotsFree    int
	SlotsMax     int
	SlotsRunning int

	Facilities []facilityOption
	Facility   facilityOption
	FacSummary string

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
	pricer := deps.TradePricer(ctx, q, path)
	p.Selector = pricer.ScopeControl()
	p.loadChars(ctx)

	p.RegionID = forgeRegionID
	if n, err := strconv.ParseInt(q.Get("region"), 10, 64); err == nil {
		for _, r := range deps.MarketRegions() {
			if r.ID == n {
				p.RegionID = n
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
	if q.Get("in") == "bid" {
		p.InBasis = "bid"
	}
	// The output sells on a sell order at the best Ask unless the
	// reader picks the instant sale (Bid) or the Mark.
	p.OutBasis = "ask"
	switch q.Get("out") {
	case "mark", "bid":
		p.OutBasis = q.Get("out")
	}
	if v, err := strconv.ParseFloat(strings.TrimSpace(q.Get("haul")), 64); err == nil && v > 0 && v < 1e6 {
		p.Haul = v
		p.HaulText = strconv.FormatFloat(v, 'f', -1, 64)
	}

	p.Level = 5
	p.LevelNote = "Reactions V assumed"
	if n, err := strconv.Atoi(q.Get("rx")); err == nil && n >= 0 && n <= 5 {
		p.Level, p.LevelSet = n, true
		p.LevelNote = "Reactions " + roman(n)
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
		var jobs esi.IndustryJobs
		if p.deps.LoadCorpSnapshot(ctx, ch.CharacterID, esi.SnapIndustryJobs, &jobs) {
			cs.JobsSeen = true
			for _, j := range jobs {
				if (j.ActivityID != 9 && j.ActivityID != 11) || j.InstallerID != ch.CharacterID {
					continue
				}
				if j.Status != "active" && j.Status != "paused" {
					continue
				}
				// A job past its end stays active until delivered: it
				// still holds its slot and its output is not in a
				// hangar yet, so it counts as running.
				end, _ := time.Parse(time.RFC3339, j.EndDate)
				cs.Running++
				cs.Jobs = append(cs.Jobs, runningJob{CharacterID: ch.CharacterID, CharName: ch.Name, ProductID: j.ProductTypeID, Runs: j.Runs, End: end, Paused: j.Status == "paused"})
			}
		}
		cs.Free = max(0, cs.Max-cs.Running)
		p.Chars = append(p.Chars, cs)
		p.SlotsFree += cs.Free
		p.SlotsMax += cs.Max
		p.SlotsRunning += cs.Running
	}
}

// loadFacilities builds the facility selector: corp refineries with a
// reactor online, the viewer's saved refineries, then the presets.
func (p *pageCtx) loadFacilities(ctx context.Context) {
	q := p.deps.DB()
	var corp, saved []facilityOption
	if p.userID != 0 {
		seen := map[int64]bool{}
		for _, c := range p.Chars {
			var structs esi.CorpStructures
			if !p.deps.LoadCorpSnapshot(ctx, c.ID, esi.SnapCorpStructures, &structs) {
				continue
			}
			for _, s := range structs {
				if seen[s.StructureID] || (s.TypeID != reactionplan.AthanorTypeID && s.TypeID != reactionplan.TataraTypeID) || !reactorOnline(s) {
					continue
				}
				seen[s.StructureID] = true
				o := p.systemFacility(ctx, s.SystemID, reactionplan.Facility{Hull: s.TypeID}, nil)
				o.Key, o.Group = "c:"+itoa(s.StructureID), "Corp refineries"
				o.Label = s.Name
				if o.Label == "" {
					o.Label = hullName(s.TypeID) + " in " + o.System
				}
				o.Label += " (corp, rigs not on file)"
				corp = append(corp, o)
			}
		}
		if rows, err := q.ListUserIndustryFacilities(ctx, p.userID); err == nil {
			for _, r := range rows {
				if r.Activity != "reaction" {
					continue
				}
				var override *float64
				if r.SciOverridePct.Valid {
					v := r.SciOverridePct.Float64 / 100
					override = &v
				}
				o := p.systemFacility(ctx, r.SystemID, reactionplan.Facility{
					Hull: r.HullTypeID, MERig: reactionplan.ParseRig(r.MeRig), TERig: reactionplan.ParseRig(r.TeRig), Tax: r.FacilityTaxPct / 100,
				}, override)
				o.Key, o.Group, o.Label = "s:"+itoa(r.ID), "Saved", r.Name
				if r.IsDefault {
					o.Label += " (default)"
				}
				saved = append(saved, o)
			}
		}
	}
	var pre []facilityOption
	for _, ps := range presets {
		f := reactionplan.Facility{Hull: ps.hull, MERig: ps.rig, TERig: ps.rig, Band: ps.band}
		o := facilityOption{Key: "p:" + ps.key, Group: "Presets", Fac: f}
		o.Label = ps.band.Label() + " " + hullName(ps.hull) + ", " + rigLabel(ps.rig) + " rigs"
		med, ok := p.g.medians[ps.band]
		if !ok {
			med, ok = p.g.medians[reactionplan.Null]
		}
		if ok {
			o.Fac.SCI, o.SCIKnown = med, true
			o.SCINote = "median " + ps.band.Label() + " system with reaction jobs"
		}
		pre = append(pre, o)
	}
	p.Facilities = append(append(append(p.Facilities, saved...), corp...), pre...)

	want := strings.TrimSpace(p.q.Get("fac"))
	pick := -1
	for i, o := range p.Facilities {
		if o.Key == want {
			pick = i
		}
	}
	if pick < 0 {
		// Default: the saved default, then any saved, then a corp
		// refinery, then the Nullsec Tatara preset.
		for i, o := range p.Facilities {
			if o.Group == "Saved" && strings.HasSuffix(o.Label, "(default)") {
				pick = i
				break
			}
		}
		if pick < 0 && len(p.Facilities) > 0 {
			pick = 0
		}
	}
	if pick >= 0 {
		p.Facilities[pick].Selected = true
		p.Facility = p.Facilities[pick]
	}
	f := p.Facility.Fac
	sci := "SCI not on file"
	if p.Facility.SCIKnown {
		sci = "SCI " + pct(f.SCI*100, 2)
	}
	p.FacSummary = fmt.Sprintf("%s (%s) · Mat %s · Time %s · %s + Tax %s + 4%% SCC",
		hullName(f.Hull), f.Band.Label(), pct(-(1-f.MaterialFactor())*100, 2), pct(-(1-f.TimeFactor(p.Level))*100, 1), sci, pct(f.Tax*100, 2))
}

// systemFacility fills a facility's band, system name and reaction
// cost index from its system; override stands in for the index.
func (p *pageCtx) systemFacility(ctx context.Context, systemID int64, f reactionplan.Facility, override *float64) facilityOption {
	o := facilityOption{System: "System " + itoa(systemID)}
	q := p.deps.DB()
	if sys, err := q.GetSDESystem(ctx, systemID); err == nil {
		o.System = sys.Name
		f.Band = reactionplan.BandOf(sys.Security, reactionplan.IsWormholeSystem(systemID))
	} else {
		f.Band = reactionplan.BandOf(0, reactionplan.IsWormholeSystem(systemID))
	}
	switch {
	case override != nil:
		f.SCI, o.SCIKnown, o.SCINote = *override, true, "entered by you"
	default:
		if row, err := q.GetIndustryCostIndex(ctx, db.GetIndustryCostIndexParams{SolarSystemID: systemID, Activity: reactionCostKey}); err == nil {
			f.SCI, o.SCIKnown, o.SCINote = row.CostIndex, true, o.System+" from ESI"
		}
	}
	if err := f.Validate(); err != nil {
		o.Warn = err.Error()
	}
	o.Fac = f
	return o
}

// reactorOnline reports whether a corp structure has a reaction
// service online.
func reactorOnline(s esi.CorpStructure) bool {
	for _, sv := range s.Services {
		if strings.Contains(strings.ToLower(sv.Name), "reaction") && strings.EqualFold(sv.State, "online") {
			return true
		}
	}
	return false
}

// unitPrices picks each type's price on the chosen basis from the
// pricing engine. Inputs: Ask (the depth price of buying from sell
// orders) or Bid (the best buy order, placing your own). Output: Mark,
// Ask (the best sell order) or Bid (selling into buy orders). A price
// the engine cannot give is a gap.
func (p *pageCtx) unitPrices(ctx context.Context, ids []int64, outputs map[int64]bool) (in, out map[int64]float64, prices map[int64]pricing.ItemPrice) {
	in, out = map[int64]float64{}, map[int64]float64{}
	prices, err := p.deps.GetItemPrices(ctx, p.RegionID, ids)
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
	pr := reactionplan.Pricing{Input: in, Output: out, Volume: p.g.volumes, Adjusted: p.adjusted(ctx), SalesTax: p.salesTax, ISKPerM3: p.Haul}
	if p.InBasis == "bid" {
		pr.InputBroker = p.broker
	}
	if p.OutBasis != "bid" {
		pr.OutputBroker = p.broker
	}
	return pr
}

// adjusted is CCP's adjusted price per type: the job fee basis only.
// A published 0 stays (the game charges nothing for that input).
func (p *pageCtx) adjusted(ctx context.Context) map[int64]float64 {
	out := map[int64]float64{}
	for id, mp := range p.deps.ValuationPrices(ctx) {
		if mp.AdjustedPrice >= 0 {
			out[id] = mp.AdjustedPrice
		}
	}
	return out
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
