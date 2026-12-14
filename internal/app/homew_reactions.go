package app

import (
	"context"
	"fmt"
	"math"
	"sort"
	"sync"
	"time"

	"evesynapse/internal/app/industryfac"
	db "evesynapse/internal/db/sqlc"
	"evesynapse/internal/esi"
	"evesynapse/internal/reactionplan"
)

func init() {
	registerHomeWidget(homeWidgetDef{
		ID: widgetReactions, Title: "Reactions", Category: wcatIndustry, Feature: "industry",
		Requires:    "reactions",
		Href:        "/industry/reactions/",
		Description: "Free reaction slots, jobs ready to deliver, and the top formula for your refinery.",
		Default:     wSize{1, 2},
		Forms: []homeWidgetForm{
			{Name: "small", Sizes: "1x1", Says: "Free reaction slots, ready jobs, and your top formula."},
			{Name: "wide", Sizes: "2x1 3x1", Says: "Reaction slots in use beside the top formula for your refinery."},
			{Name: "tall", Sizes: "1x2 1x3", Says: "Free slots, reaction jobs ready or running, and your top formula."},
			{Name: "medium", Sizes: "2x2 2x3", Says: "Reaction slot meter, active jobs with re-plan links, and top formulas."},
			{Name: "large", Sizes: "3x2 3x3", Says: "Active reaction jobs, top formulas for your refinery, and each pilot's slots."},
		},
		Needs:   []string{esi.SnapIndustryJobs, esi.SnapSkills},
		Options: []widgetOption{optScope()},
		Build:   buildReactionsWidget,
	})
}

type reactionHomeJob struct {
	Char       string
	CharID     int64
	Product    string
	TypeID     int64
	Runs       int64
	Ready      bool
	EndRaw     string
	Ends       string
	Left       string
	ReplanHref string
	end        time.Time
}

type reactionHomeFormula struct {
	TypeID  int64
	Name    string
	SlotDay string
	Href    string
	rate    float64
}

type reactionsHomeView struct {
	Known    bool
	Lead     wLead
	Empty    wEmpty
	Summary  string
	FacLabel string
	Slots    []industryMeter
	Jobs     []reactionHomeJob
	Top      []reactionHomeFormula
	Best     *reactionHomeFormula
	Pilots   []industryPilot
	Note     string
}

type rxWidgetCacheKey struct {
	app      *Application
	regionID int64
	hull     int64
	band     reactionplan.Band
	meRig    reactionplan.RigTier
	teRig    reactionplan.RigTier
	sci      float64
	tax      float64
	level    int
	inBasis  string
	outBasis string
	haul     float64
}

type rxWidgetCacheEntry struct {
	at  time.Time
	top []reactionHomeFormula
}

type rxWidgetSDE struct {
	frows    []db.ListSDEReactionsRow
	matsByBP map[int64][]reactionplan.Material
	products []int64
	allIDs   []int64
}

var (
	rxWidgetMu       sync.Mutex
	rxWidgetCache    = map[rxWidgetCacheKey]rxWidgetCacheEntry{}
	rxWidgetSDEMu    sync.Mutex
	rxWidgetSDECache = map[*Application]*rxWidgetSDE{}
)

func (app *Application) invalidateRxWidgetSDE() {
	rxWidgetSDEMu.Lock()
	delete(rxWidgetSDECache, app)
	rxWidgetSDEMu.Unlock()
}

func (app *Application) cachedRxWidgetSDE(ctx context.Context) *rxWidgetSDE {
	rxWidgetSDEMu.Lock()
	if s, ok := rxWidgetSDECache[app]; ok {
		rxWidgetSDEMu.Unlock()
		return s
	}
	rxWidgetSDEMu.Unlock()

	frows, err := app.queries.ListSDEReactions(ctx)
	if err != nil || len(frows) == 0 {
		return nil
	}
	mrows, err := app.queries.ListSDEReactionMaterials(ctx)
	if err != nil {
		return nil
	}
	matsByBP := make(map[int64][]reactionplan.Material, len(frows))
	idSet := make(map[int64]bool, len(frows)*3)
	products := make([]int64, 0, len(frows))
	for _, r := range frows {
		idSet[r.ProductTypeID] = true
		products = append(products, r.ProductTypeID)
	}
	for _, m := range mrows {
		matsByBP[m.BlueprintTypeID] = append(matsByBP[m.BlueprintTypeID], reactionplan.Material{TypeID: m.MaterialTypeID, Quantity: m.Quantity})
		idSet[m.MaterialTypeID] = true
	}
	allIDs := make([]int64, 0, len(idSet))
	for id := range idSet {
		allIDs = append(allIDs, id)
	}
	s := &rxWidgetSDE{frows: frows, matsByBP: matsByBP, products: products, allIDs: allIDs}
	rxWidgetSDEMu.Lock()
	rxWidgetSDECache[app] = s
	rxWidgetSDEMu.Unlock()
	return s
}

func buildReactionsWidget(ctx context.Context, app *Application, in *widgetInput) any {
	now := time.Now().UTC()
	v := &reactionsHomeView{}

	var jobs []reactionHomeJob
	var nameIDs []int64
	var charIDs []int64
	used, have, ready, running := 0, 0, 0, 0
	bestLevel, levelSeen := 5, false
	skillsMissing := 0

	for _, b := range in.Bundles {
		charIDs = append(charIDs, b.ch.CharacterID)
		if b.jobsKnown {
			v.Known = true
			for _, j := range b.jobs {
				if j.ActivityID != 11 {
					continue
				}
				state := jobState(j, now)
				if state != "active" && state != "ready" && state != "paused" {
					continue
				}
				used++
				nameID := j.ProductTypeID
				if nameID == 0 {
					nameID = j.BlueprintTypeID
				}
				row := reactionHomeJob{
					Char:       b.ch.Name,
					CharID:     b.ch.CharacterID,
					TypeID:     nameID,
					Runs:       max(int64(1), j.Runs),
					Ready:      state == "ready",
					EndRaw:     j.EndDate,
					Ends:       formatFinish(j.EndDate),
					ReplanHref: fmt.Sprintf("/industry/reactions/plan/?target=%d&mode=runs&runs=%d", nameID, max(int64(1), j.Runs)),
				}
				row.end, _ = parseRFC3339(j.EndDate)
				if row.Ready {
					ready++
				} else {
					running++
					if !row.end.IsZero() {
						row.Left = humanDuration(row.end.Sub(now))
					}
				}
				nameIDs = append(nameIDs, nameID)
				jobs = append(jobs, row)
			}
		}
		if b.skillsKnown {
			v.Known = true
			sk := briefingSkillLevels(b.skills)
			m := slotMaxFor(sk)[slotReactions]
			have += m
			lv := sk[reactionplan.ReactionsSkill]
			if !levelSeen || lv > bestLevel {
				bestLevel, levelSeen = lv, true
			}
			if in.Draws("large") {
				u := 0
				if b.jobsKnown {
					u = slotsUsed(b.jobs, now)[slotReactions]
				}
				meter := industryMeter{Name: "Reactions", Text: fmt.Sprintf("%d of %d", u, m)}
				if m > 0 {
					meter.Pct = min(float64(u)*100/float64(m), 100)
				}
				if u > m {
					meter.Tone = "warn"
				}
				v.Pilots = append(v.Pilots, industryPilot{Name: b.ch.Name, CharID: b.ch.CharacterID, Meters: []industryMeter{meter}})
			}
		} else {
			skillsMissing++
		}
	}

	if !v.Known {
		v.Empty = wEmpty{Text: "Reaction slots and jobs appear here once your characters have synced."}
		return v
	}

	sort.SliceStable(jobs, func(i, j int) bool {
		if jobs[i].Ready != jobs[j].Ready {
			return jobs[i].Ready
		}
		return jobs[i].end.Before(jobs[j].end)
	})
	if len(jobs) > 12 {
		jobs = jobs[:12]
	}
	if len(nameIDs) > 0 {
		names := app.esi.CachedTypeNames(ctx, nameIDs)
		for i := range jobs {
			if n := names[jobs[i].TypeID]; n != "" {
				jobs[i].Product = n
			} else {
				jobs[i].Product = fmt.Sprintf("Type #%d", jobs[i].TypeID)
			}
		}
	}
	v.Jobs = jobs

	free := max(0, have-used)
	sub := fmt.Sprintf("%d of %d used", used, have)
	if ready > 0 {
		sub += fmt.Sprintf(" · %d ready", ready)
	} else if running > 0 {
		sub += fmt.Sprintf(" · %d running", running)
	}
	v.Lead = wLead{
		Label: "Free reaction slots",
		Value: esi.FormatInt(int64(free)),
		Full:  fmt.Sprintf("%d of %d reaction slots free", free, have),
		Sub:   sub,
		Href:  "/industry/reactions/plan/",
	}
	v.Summary = fmt.Sprintf("%d free of %d · %d ready", free, have, ready)

	if in.Draws("wide") || in.Draws("medium") {
		meter := industryMeter{Name: "Reactions", Text: fmt.Sprintf("%d of %d", used, have)}
		if have > 0 {
			meter.Pct = min(float64(used)*100/float64(have), 100)
		}
		if used > have {
			meter.Tone = "warn"
		}
		v.Slots = []industryMeter{meter}
	}

	// Best formulas for the reader's preferred or default refinery (cached).
	topCap := 1
	if in.Draws("medium") {
		topCap = 3
	}
	if in.Draws("large") {
		topCap = 5
	}
	top, facLabel := app.topReactionFormulas(ctx, in.UserID, charIDs, bestLevel)
	v.FacLabel = facLabel
	if len(top) > topCap {
		top = top[:topCap]
	}
	v.Top = top
	if len(top) > 0 {
		b := top[0]
		v.Best = &b
	}
	if len(jobs) == 0 {
		v.Empty = wEmpty{Text: "No reaction jobs running.", Step: "Pick a formula in the Reaction Screener.", Href: "/industry/reactions/"}
	}
	if skillsMissing > 0 && len(v.Slots) > 0 {
		v.Note = fmt.Sprintf("Slots leave out %d character%s whose skills have not synced.", skillsMissing, pluralSuffix(skillsMissing))
	}
	return v
}

func (app *Application) topReactionFormulas(ctx context.Context, userID int64, charIDs []int64, level int) ([]reactionHomeFormula, string) {
	regionID := int64(10000002)
	inBasis, outBasis, facPref := "ask", "ask", ""
	haul := 0.0
	if userID > 0 {
		if pref, err := app.queries.GetUserReactionPrefs(ctx, userID); err == nil {
			if pref.RegionID > 0 {
				regionID = pref.RegionID
			}
			if pref.InBasis == "bid" {
				inBasis = "bid"
			}
			if pref.OutBasis == "bid" || pref.OutBasis == "mark" {
				outBasis = pref.OutBasis
			}
			if pref.Facility != "" {
				facPref = pref.Facility
			}
			if pref.HaulIskM3 > 0 {
				haul = pref.HaulIskM3
			}
			if pref.RxLevel >= 0 && pref.RxLevel <= 5 {
				level = int(pref.RxLevel)
			}
		}
	}
	opts := industryfac.Refineries(ctx, app, userID, charIDs)
	if len(opts) == 0 {
		return nil, ""
	}
	picked := opts[industryfac.Pick(opts, facPref)]

	f := picked.Fac
	ck := rxWidgetCacheKey{
		app: app, regionID: regionID,
		hull: f.Hull, band: f.Band, meRig: f.MERig, teRig: f.TERig, sci: f.SCI, tax: f.Tax,
		level: level, inBasis: inBasis, outBasis: outBasis, haul: haul,
	}
	rxWidgetMu.Lock()
	if e, ok := rxWidgetCache[ck]; ok && time.Since(e.at) < 2*time.Minute {
		rxWidgetMu.Unlock()
		return e.top, picked.Name
	}
	rxWidgetMu.Unlock()

	sde := app.cachedRxWidgetSDE(ctx)
	if sde == nil {
		return nil, picked.Name
	}
	frows, matsByBP, products, allIDs := sde.frows, sde.matsByBP, sde.products, sde.allIDs
	prices, err := app.GetItemPrices(ctx, regionID, allIDs)
	if err != nil {
		return nil, picked.Name
	}
	inP, outP := map[int64]float64{}, map[int64]float64{}
	for id, ip := range prices {
		if inBasis == "bid" {
			inP[id] = ip.Bid
		} else if ip.Ask > 0 {
			inP[id] = ip.Ask
		} else {
			inP[id] = ip.Mark
		}
		switch outBasis {
		case "bid":
			outP[id] = ip.Bid
		case "mark":
			outP[id] = ip.Mark
		default:
			if ip.Ask > 0 {
				outP[id] = ip.Ask
			} else {
				outP[id] = ip.Mark
			}
		}
	}
	valPrices := app.ValuationPrices(ctx)
	adj := make(map[int64]float64, len(allIDs))
	for _, id := range allIDs {
		if vp, ok := valPrices[id]; ok && vp.AdjustedPrice >= 0 {
			adj[id] = vp.AdjustedPrice
		}
	}
	demand := map[int64]db.ListReactionDemandRow{}
	if drows, err := app.queries.ListReactionDemand(ctx, db.ListReactionDemandParams{RegionID: regionID, TypeIds: products}); err == nil {
		for _, d := range drows {
			demand[d.TypeID] = d
		}
	}
	pr := reactionplan.Pricing{
		Input: inP, Output: outP, Adjusted: adj,
		SalesTax: 0.036, OutputBroker: 0.03, ISKPerM3: haul,
	}
	if outBasis == "bid" {
		pr.OutputBroker = 0
	}
	if inBasis == "bid" {
		pr.InputBroker = 0.03
	}

	var ranked []reactionHomeFormula
	for _, r := range frows {
		f := &reactionplan.Formula{
			FormulaTypeID:   r.BlueprintTypeID,
			ProductTypeID:   r.ProductTypeID,
			ProductQuantity: r.ProductQuantity,
			TimeSeconds:     r.ManufacturingTimeSeconds,
			Category:        reactionplan.CategoryOfGroup(r.GroupName),
			Materials:       matsByBP[r.BlueprintTypeID],
		}
		e := reactionplan.Screen(f, picked.Fac, level, pr)
		if len(e.Missing) > 0 || !e.FeesKnown || e.NetProfit <= 0 || math.IsNaN(e.ISKPerSlotDay) {
			continue
		}
		d := demand[r.ProductTypeID]
		dm := reactionplan.DemandOf(e.OutputUnits, d.AvgVol7d)
		if !dm.Known || dm.ShareOf7dPct > 100 {
			continue
		}
		ranked = append(ranked, reactionHomeFormula{
			TypeID:  r.ProductTypeID,
			Name:    r.ProductName,
			SlotDay: esi.FormatISK(e.ISKPerSlotDay) + "/d",
			Href:    fmt.Sprintf("/industry/reactions/plan/?target=%d", r.ProductTypeID),
			rate:    e.ISKPerSlotDay,
		})
	}
	sort.SliceStable(ranked, func(i, j int) bool { return ranked[i].rate > ranked[j].rate })
	if len(ranked) > 8 {
		ranked = ranked[:8]
	}

	rxWidgetMu.Lock()
	if len(rxWidgetCache) > 32 {
		cutoff := time.Now().Add(-2 * time.Minute)
		for k, v := range rxWidgetCache {
			if v.at.Before(cutoff) {
				delete(rxWidgetCache, k)
			}
		}
	}
	rxWidgetCache[ck] = rxWidgetCacheEntry{at: time.Now(), top: ranked}
	rxWidgetMu.Unlock()
	return ranked, picked.Name
}
