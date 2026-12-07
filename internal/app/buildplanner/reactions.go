package buildplanner

import (
	"context"
	"net/url"
	"strconv"
	"strings"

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

// planReactions reads the reaction settings: react=1 expands reaction
// products into their formulas, rfac picks the refinery from the
// shared list (saved, corp, presets; default as industryfac.Pick).
// reactionsLevel is the Reactions skill the times use.
func (app *planner) planReactions(ctx context.Context, q url.Values, characterIDs []int64, reactionsLevel int, levelKnown bool) (planReactionView, buildplan.ReactionFacility) {
	view := planReactionView{On: q.Get("react") == "1"}
	opts := industryfac.Refineries(ctx, app.deps, app.deps.UserID(ctx), characterIDs)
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
	}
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
	for _, ch := range chars {
		trained, ok := data.Skills[ch.CharacterID]
		if !ok {
			continue
		}
		known = true
		capSlots := reactionplan.Slots(trained[reactionplan.MassReactionsSkill], trained[reactionplan.AdvancedMassReactionSkill])
		total += capSlots
		used := 0
		var jobs esi.IndustryJobs
		if app.deps.LoadCorpSnapshot(ctx, ch.CharacterID, esi.SnapIndustryJobs, &jobs) {
			for _, j := range jobs {
				if (j.ActivityID == 9 || j.ActivityID == 11) && j.InstallerID == ch.CharacterID && (j.Status == "active" || j.Status == "ready" || j.Status == "paused") {
					used++
				}
			}
		}
		free += max(0, capSlots-used)
	}
	return free, total, known
}

// cloneValues copies a query so a render can rewrite it.
func cloneValues(q url.Values) url.Values {
	out := make(url.Values, len(q))
	for k, v := range q {
		out[k] = append([]string(nil), v...)
	}
	return out
}

// planSavedStructure turns structure=s:<id> (one of the viewer's
// saved engineering complexes; with no structure picked, the default
// one) into the planner's own fields: the hull, its rig tier, the
// facility tax and the build system. It rewrites the query in place
// and reports the saved name.
func (app *planner) planSavedStructure(ctx context.Context, q url.Values) (string, []plannerChoice) {
	rows := industryfac.Saved(ctx, app.deps, app.deps.UserID(ctx), "manufacturing")
	want := q.Get("structure")
	if !q.Has("structure") {
		// No pick yet: the viewer's default saved complex.
		for _, r := range rows {
			if r.IsDefault {
				want = "s:" + strconv.FormatInt(r.ID, 10)
			}
		}
	}
	var choices []plannerChoice
	name := ""
	for _, r := range rows {
		key := "s:" + strconv.FormatInt(r.ID, 10)
		choices = append(choices, plannerChoice{Value: key, Label: r.Name, Selected: key == want})
		if key != want {
			continue
		}
		name = r.Name
		q.Set("structure", strconv.FormatInt(r.HullTypeID, 10))
		rig := r.MeRig
		if rig == "none" {
			rig = ""
		}
		q.Set("rig", rig)
		q.Set("ftax", strconv.FormatFloat(r.FacilityTaxPct, 'f', -1, 64))
		q.Set("system", strconv.FormatInt(r.SystemID, 10))
	}
	return name, choices
}
