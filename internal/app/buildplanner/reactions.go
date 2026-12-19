package buildplanner

import (
	"context"
	"net/url"
	"strconv"
	"strings"

	"evesynapse/internal/app/chainmap"
	"evesynapse/internal/app/industryfac"
	"evesynapse/internal/buildplan"
	db "evesynapse/internal/db/sqlc"
	"evesynapse/internal/esi"
	"evesynapse/internal/reactionplan"
)

// plannerChoice is one option in a planner settings select.
type plannerChoice struct {
	Value, Label string
	Selected     bool
}

// planReactionView is what the settings and the plan say about
// reaction chains: whether they expand, in which refinery, and the
// facility's figures in one line.
type planReactionView struct {
	On         bool
	Facilities []plannerChoice
	Note       string
}

// planReactionExact tells the planner how to resolve an exact saved
// refinery per reaction node. Enabled is false for legacy tier refineries.
type planReactionExact struct {
	Enabled         bool
	SavedID         int64
	SkillTimeFactor float64
	Name            string
}

// planReactions reads the reaction settings: react=1 expands reaction
// products into their formulas, rfac picks the refinery from the shared
// list plus saved exact refineries (default as industryfac.Pick).
// reactionsLevel is the Reactions skill the times use.
func (app *planner) planReactions(ctx context.Context, q url.Values, characterIDs []int64, reactionsLevel int, levelKnown bool) (planReactionView, buildplan.ReactionFacility, planReactionExact) {
	view := planReactionView{On: q.Get("react") == "1"}
	opts := industryfac.ProductRefineries(ctx, app.deps, app.deps.UserID(ctx), characterIDs)
	pick := industryfac.Pick(opts, q.Get("rfac"))
	for i, o := range opts {
		view.Facilities = append(view.Facilities, plannerChoice{Value: o.Key, Label: o.Label, Selected: i == pick})
	}
	o := opts[pick]
	fac := o.Fac
	level := "Reactions V assumed"
	if levelKnown {
		level = "Reactions " + strconv.Itoa(reactionsLevel)
	}
	sci := "SCI not on file"
	if o.SCIKnown {
		sci = "SCI " + strconv.FormatFloat(fac.SCI*100, 'f', 2, 64) + "% (" + o.SCINote + ")"
	}
	if o.ExactFit || o.RigFitMode == "exact" {
		// Exact refineries resolve each reaction node's product-specific
		// material, time and cost factors separately. Scalar material,
		// time and cost factors stay neutral so legacy tiers can never leak
		// in; the Reactions skill is applied once by the exact resolver.
		view.Note = "Reactions run in " + o.Name + " (exact rig fit): product-specific material and time factors per formula (" +
			level + "), " + sci + ", tax " + strconv.FormatFloat(fac.Tax*100, 'f', 2, 64) + "%."
		return view, buildplan.ReactionFacility{
			MatFactor: 1, TimeFactor: 1, CostFactor: 1, CostIndex: fac.SCI, Tax: fac.Tax,
		}, planReactionExact{
			Enabled:         true,
			SavedID:         o.SavedID,
			SkillTimeFactor: reactionSkillTimeFactor(reactionsLevel),
			Name:            o.Name,
		}
	}
	rigs := ""
	if !o.RigsKnown {
		rigs = " (rigs not on file)"
	}
	view.Note = "Reactions run in " + o.Name + rigs + ": material " +
		strconv.FormatFloat(-(1-fac.MaterialFactor())*100, 'f', 2, 64) + "%, time " +
		strconv.FormatFloat(-(1-fac.TimeFactor(reactionsLevel))*100, 'f', 1, 64) + "% (" + level + "), " +
		sci + ", tax " + strconv.FormatFloat(fac.Tax*100, 'f', 2, 64) + "%."
	return view, buildplan.ReactionFacility{
		MatFactor:  fac.MaterialFactor(),
		TimeFactor: fac.TimeFactor(reactionsLevel),
		CostIndex:  fac.SCI,
		Tax:        fac.Tax,
	}, planReactionExact{}
}

// reactionSkillTimeFactor is the Reactions skill's single time multiplier:
// 4% per level, clamped to 0..5, matching reactionplan.Options.ProductFactor.
func reactionSkillTimeFactor(level int) float64 {
	if level < 0 {
		level = 0
	}
	if level > 5 {
		level = 5
	}
	return 1 - 0.04*float64(level)
}

// planReactionSlots is how many reaction jobs run at once: the rslots
// setting, else the acting pilot's 1 + Mass Reactions + Advanced Mass
// Reactions, else one.
func planReactionSlots(raw string, data plannerScopeData, owner *db.Character) (int, string) {
	if n, err := strconv.Atoi(strings.TrimSpace(raw)); err == nil && n >= 1 && n <= reactionplan.MaxSlotsPerCharacter {
		return n, "Manual reaction slot count."
	}
	if owner == nil {
		return 1, "One reaction slot: no Mass Reactions on file."
	}
	trained, ok := data.Skills[owner.CharacterID]
	if !ok {
		return 1, "One reaction slot: no skills on file for " + owner.Name + "."
	}
	n := reactionplan.Slots(trained[reactionplan.MassReactionsSkill], trained[reactionplan.AdvancedMassReactionSkill])
	return n, owner.Name + "'s reaction slots (Mass Reactions)."
}

// planFreeReactionSlots counts how many reaction slots are currently
// free across the scoped characters, so REACT node links can show
// free vs full slot availability.
func (app *planner) planFreeReactionSlots(ctx context.Context, chars []db.Character, data plannerScopeData) (free, total int, known bool) {
	if len(chars) == 0 {
		return 0, 0, false
	}
	ids := make([]int64, 0, len(chars))
	for _, ch := range chars {
		ids = append(ids, ch.CharacterID)
	}
	jobs := app.deps.IndustryJobs(ctx, ids)
	allJobsLoaded := true
	for _, ch := range chars {
		trained, ok := data.Skills[ch.CharacterID]
		if !ok {
			continue
		}
		known = true
		allJobsLoaded = allJobsLoaded && jobs.Loaded[ch.CharacterID]
		capSlots := reactionplan.Slots(trained[reactionplan.MassReactionsSkill], trained[reactionplan.AdvancedMassReactionSkill])
		total += capSlots
		used := 0
		for _, j := range jobs.ByCharacter[ch.CharacterID] {
			if (j.ActivityID == 9 || j.ActivityID == 11) && j.InstallerID == ch.CharacterID && j.OccupiesSlot() {
				used++
			}
		}
		free += max(0, capSlots-used)
	}
	known = known && allJobsLoaded && len(jobs.Notes) == 0
	return free, total, known
}

// buildPlanChainMap builds the shared server-rendered decision map for
// the Build Planner (matching the Optimized preset). Readers without
// JavaScript see the complete stage map, costs and cross-planner links;
// plan.js upgrades #plan-map in place when JavaScript is on.
func buildPlanChainMap(meta *planPayload) *chainmap.Map {
	if meta == nil || meta.Root == nil {
		return nil
	}
	type entry struct {
		node *planNodeDTO
		dec  string
		cost int64
	}
	byDepth := map[int][]entry{}
	maxDepth := 0
	var walk func(n *planNodeDTO, depth int, isRoot bool)
	walk = func(n *planNodeDTO, depth int, isRoot bool) {
		if n == nil {
			return
		}
		dec := "buy"
		switch {
		case n.Short <= 0:
			dec = "have"
		case isRoot && n.Build:
			dec = "build"
		case n.Build:
			if !n.DeltaOn || n.Delta >= 0 {
				dec = "build"
			}
		}
		cost := n.Buy
		if dec == "build" {
			cost = n.BuildCost
		} else if dec == "have" {
			cost = 0
		}
		byDepth[depth] = append(byDepth[depth], entry{node: n, dec: dec, cost: cost})
		if depth > maxDepth {
			maxDepth = depth
		}
		if dec == "build" {
			for _, k := range n.Kids {
				walk(k, depth+1, false)
			}
		}
	}
	walk(meta.Root, 0, true)

	rxLinkFor := func(n *planNodeDTO) (href, cls, title string) {
		if !meta.RxEnabled {
			return "", "", ""
		}
		href = "/industry/reactions/plan/?target=" + strconv.FormatInt(n.ID, 10)
		if n.Runs > 0 {
			href += "&mode=runs&runs=" + strconv.FormatInt(n.Runs, 10)
		}
		if meta.RxFacility != "" {
			href += "&fac=" + url.QueryEscape(meta.RxFacility)
		}
		if meta.Market != "" && meta.Market != "guide" {
			href += "&region=" + url.QueryEscape(meta.Market)
		}
		cls = "cmap-rx-link"
		title = "Open chain in Reaction Planner"
		if meta.RxSlotsKnown {
			if meta.RxSlotsFree > 0 {
				cls += " cmap-rx-free"
				title = strconv.Itoa(meta.RxSlotsFree) + " of " + strconv.Itoa(meta.RxSlotsTotal) + " reaction slots free: open chain in Reaction Planner"
			} else {
				cls += " cmap-rx-full"
				title = "All " + strconv.Itoa(meta.RxSlotsTotal) + " reaction slots in use: open chain in Reaction Planner"
			}
		}
		return href, cls, title
	}

	var stages []chainmap.Stage
	for d := 0; d <= maxDepth; d++ {
		rows := byDepth[d]
		if len(rows) == 0 {
			continue
		}
		topCost := int64(0)
		for _, e := range rows {
			if e.cost > topCost {
				topCost = e.cost
			}
		}
		label := "Materials"
		switch {
		case d == 0:
			label = "Final assembly"
		case d == 1 && maxDepth > 1:
			label = "Sub-assemblies"
		case d < maxDepth:
			label = "Components"
		}
		st := chainmap.Stage{Depth: d, Label: label, Dense: len(rows) > 8}
		for _, e := range rows {
			n := e.node
			c := chainmap.Card{TypeID: n.ID, Name: n.Name}
			switch e.dec {
			case "have":
				c.Chip, c.Tone, c.Cost, c.Meta, c.HideBar = "HAVE", "have", "Covered", "covered by stock", true
			case "build":
				c.Chip, c.Tone = "BUILD", "build"
				if n.Reaction {
					c.Chip = "REACT"
				}
				c.Cost = iskCompactCents(e.cost)
				c.Meta = strconv.FormatInt(n.Runs, 10) + " runs · " + planShortDur(n.TimeSec)
			default:
				c.Chip, c.Tone, c.BarTone = "BUY", "buy", "buy"
				if n.Known {
					c.Cost = iskCompactCents(e.cost)
					c.Meta = esi.FormatInt(n.Short) + " × " + iskCompactCents(n.Unit)
				} else {
					c.Cost = "-"
					c.Meta = esi.FormatInt(n.Short) + " units"
				}
			}
			if !n.Build && n.Origin == "pi" {
				c.Note = "Planetary interaction"
				if n.OriginTier != "" {
					c.Note += " · " + n.OriginTier
				}
				c.LinkHref = "/industry/pi/?product=" + url.QueryEscape(n.Name)
				c.LinkLabel = "PI planner"
			} else if n.Reaction {
				href, cls, title := rxLinkFor(n)
				c.LinkHref, c.LinkLabel, c.LinkClass, c.LinkTitle = href, "Reaction Planner", cls, title
			} else if !n.Build && n.Origin == "reaction" {
				c.Note = "Reaction product"
				href, cls, title := rxLinkFor(n)
				c.LinkHref, c.LinkLabel, c.LinkClass, c.LinkTitle = href, "Reaction Planner", cls, title
			}
			w := 0.0
			if topCost > 0 && e.cost > 0 {
				w = float64(e.cost) / float64(topCost) * 100
			}
			c.W = strconv.FormatFloat(w, 'f', 1, 64)
			st.Cards = append(st.Cards, c)
		}
		stages = append(stages, st)
	}
	return &chainmap.Map{Stages: stages}
}

func planShortDur(sec int64) string {
	if sec < 60 {
		return strconv.FormatInt(sec, 10) + "s"
	}
	mins := sec / 60
	if mins < 60 {
		return strconv.FormatInt(mins, 10) + "m"
	}
	h := mins / 60
	m := mins % 60
	if h < 24 {
		if m == 0 {
			return strconv.FormatInt(h, 10) + "h"
		}
		return strconv.FormatInt(h, 10) + "h " + strconv.FormatInt(m, 10) + "m"
	}
	d := h / 24
	h = h % 24
	if h == 0 {
		return strconv.FormatInt(d, 10) + "d"
	}
	return strconv.FormatInt(d, 10) + "d " + strconv.FormatInt(h, 10) + "h"
}

// cloneValues copies a query so a render can rewrite it.
func cloneValues(q url.Values) url.Values {
	out := make(url.Values, len(q))
	for k, v := range q {
		out[k] = append([]string(nil), v...)
	}
	return out
}

// planStructurePick is the engineering complex chosen for a build
// plan (a saved structure or a corporation complex) plus the dropdown
// choices for both groups.
type planStructurePick struct {
	Name           string
	MERig          string // "t1", "t2", or ""
	TERig          string // "t1", "t2", or ""
	HasOverride    bool
	HasSCIOverride bool
	SCIOverride    float64 // percent
	SavedChoices   []plannerChoice
	CorpChoices    []plannerChoice
	SavedID        int64
	ExactFit       bool
}

// planSavedStructure turns structure=s:<id> (one of the viewer's
// saved engineering complexes; with no structure picked, the default
// one) or structure=c:<structure_id> (a corporation complex) into the
// planner's own fields: the hull, its ME/TE rig tiers, facility tax,
// build system and optional wormhole cost index override. It rewrites
// the query in place and returns the resolved pick and choices.
func (app *planner) planSavedStructure(ctx context.Context, q url.Values, characterIDs []int64) planStructurePick {
	opts := industryfac.Complexes(ctx, app.deps, app.deps.UserID(ctx), characterIDs)
	want := q.Get("structure")
	if !q.Has("structure") {
		// No pick yet: the viewer's default saved complex.
		for _, o := range opts {
			if o.Default {
				want = o.Key
				break
			}
		}
	}
	var pick planStructurePick
	for _, o := range opts {
		ch := plannerChoice{Value: o.Key, Label: o.Label, Selected: o.Key == want}
		if o.Group == industryfac.GroupCorpComplexes {
			pick.CorpChoices = append(pick.CorpChoices, ch)
		} else {
			pick.SavedChoices = append(pick.SavedChoices, ch)
		}
		if o.Key != want {
			continue
		}
		pick.Name = o.Name
		pick.SavedID = o.SavedID
		pick.ExactFit = o.ExactFit
		pick.HasOverride = true
		me := string(o.Fac.MERig)
		if me == "none" {
			me = ""
		}
		te := string(o.Fac.TERig)
		if te == "none" {
			te = ""
		}
		pick.MERig, pick.TERig = me, te
		if o.SCIOverride.Valid {
			pick.HasSCIOverride = true
			pick.SCIOverride = o.SCIOverride.Float64
		}
		q.Set("structure", strconv.FormatInt(o.Fac.Hull, 10))
		q.Set("rig", me)
		q.Set("ftax", strconv.FormatFloat(o.Fac.Tax*100, 'f', -1, 64))
		q.Set("system", strconv.FormatInt(o.SystemID, 10))
	}
	return pick
}
