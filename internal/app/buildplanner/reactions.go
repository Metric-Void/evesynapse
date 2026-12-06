package buildplanner

import (
	"context"
	"database/sql"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"time"

	"evesynapse/internal/buildplan"
	db "evesynapse/internal/db/sqlc"
	"evesynapse/internal/logging"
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

// Reaction cost index medians per band, the presets' SCI, read once
// an hour (the same figure the Reactions tool uses).
var (
	rxMedianMu sync.Mutex
	rxMedians  map[reactionplan.Band]float64
	rxMedianAt time.Time
)

func (app *planner) reactionMedians(ctx context.Context) map[reactionplan.Band]float64 {
	rxMedianMu.Lock()
	defer rxMedianMu.Unlock()
	if rxMedians != nil && time.Since(rxMedianAt) < time.Hour {
		return rxMedians
	}
	out := map[reactionplan.Band]float64{}
	rows, err := app.queries.ListReactionCostIndexMedians(ctx)
	if err != nil {
		logging.Errorf("planner: reaction cost index medians: %v", err)
		if rxMedians != nil {
			return rxMedians
		}
		return out
	}
	for _, r := range rows {
		out[reactionplan.ParseBand(r.Band)] = r.Median
	}
	rxMedians, rxMedianAt = out, time.Now()
	return out
}

// planReactions reads the reaction settings: react=1 expands reaction
// products into their formulas, rfac picks the refinery (s:<saved id>
// or p:<preset>; default the viewer's default saved refinery, else
// the first preset). reactionsLevel is the Reactions skill the times
// use.
func (app *planner) planReactions(ctx context.Context, q url.Values, reactionsLevel int, levelKnown bool) (planReactionView, buildplan.ReactionFacility) {
	view := planReactionView{On: q.Get("react") == "1"}
	userID := app.deps.UserID(ctx)
	var saved []db.UserIndustryFacility
	if userID != 0 {
		if rows, err := app.queries.ListUserIndustryFacilities(ctx, userID); err == nil {
			for _, r := range rows {
				if r.Activity == "reaction" {
					saved = append(saved, r)
				}
			}
		}
	}
	want := strings.TrimSpace(q.Get("rfac"))
	if want == "" {
		for _, r := range saved {
			if r.IsDefault {
				want = "s:" + strconv.FormatInt(r.ID, 10)
			}
		}
	}
	if want == "" && len(saved) > 0 {
		want = "s:" + strconv.FormatInt(saved[0].ID, 10)
	}
	if want == "" {
		want = "p:" + reactionplan.Presets[0].Key
	}
	var fac reactionplan.Facility
	label, sciNote, found := "", "", false
	for _, r := range saved {
		key := "s:" + strconv.FormatInt(r.ID, 10)
		view.Facilities = append(view.Facilities, plannerChoice{Value: key, Label: r.Name, Selected: key == want})
		if key == want {
			found, label = true, r.Name
			fac = reactionplan.Facility{Hull: r.HullTypeID, MERig: reactionplan.ParseRig(r.MeRig), TERig: reactionplan.ParseRig(r.TeRig), Tax: r.FacilityTaxPct / 100}
			fac, sciNote = app.reactionSystem(ctx, fac, r.SystemID, r.SciOverridePct)
		}
	}
	medians := app.reactionMedians(ctx)
	for _, ps := range reactionplan.Presets {
		key := "p:" + ps.Key
		view.Facilities = append(view.Facilities, plannerChoice{Value: key, Label: ps.Label(), Selected: key == want})
		if key == want {
			found, label = true, ps.Label()
			fac = ps.Facility()
			med, ok := medians[ps.Band]
			if !ok {
				med, ok = medians[reactionplan.Null]
			}
			if ok {
				fac.SCI, sciNote = med, "median "+ps.Band.Label()+" system with reaction jobs"
			}
		}
	}
	if !found {
		ps := reactionplan.Presets[0]
		fac, label = ps.Facility(), ps.Label()
		view.Facilities[len(saved)].Selected = true
		if med, ok := medians[ps.Band]; ok {
			fac.SCI, sciNote = med, "median "+ps.Band.Label()+" system with reaction jobs"
		}
	}
	level := "Reactions V assumed"
	if levelKnown {
		level = "Reactions " + strconv.Itoa(reactionsLevel)
	}
	sci := "SCI not on file"
	if fac.SCI > 0 {
		sci = "SCI " + strconv.FormatFloat(fac.SCI*100, 'f', 2, 64) + "% (" + sciNote + ")"
	}
	view.Note = "Reactions run in " + label + ": material " +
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

// reactionSystem fills a saved refinery's band and reaction cost
// index from its system; a saved override stands in for the index.
func (app *planner) reactionSystem(ctx context.Context, fac reactionplan.Facility, systemID int64, override sql.NullFloat64) (reactionplan.Facility, string) {
	if sys, err := app.queries.GetSDESystem(ctx, systemID); err == nil {
		fac.Band = reactionplan.BandOf(sys.Security, reactionplan.IsWormholeSystem(systemID))
	}
	if override.Valid {
		fac.SCI = override.Float64 / 100
		return fac, "entered by you"
	}
	if row, err := app.queries.GetIndustryCostIndex(ctx, db.GetIndustryCostIndexParams{SolarSystemID: systemID, Activity: "reaction"}); err == nil {
		fac.SCI = row.CostIndex
		return fac, "from ESI"
	}
	return fac, ""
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
	userID := app.deps.UserID(ctx)
	if userID == 0 {
		return "", nil
	}
	rows, err := app.queries.ListUserIndustryFacilities(ctx, userID)
	if err != nil {
		return "", nil
	}
	want := q.Get("structure")
	if !q.Has("structure") {
		// No pick yet: the viewer's default saved complex.
		for _, r := range rows {
			if r.Activity == "manufacturing" && r.IsDefault {
				want = "s:" + strconv.FormatInt(r.ID, 10)
			}
		}
	}
	var choices []plannerChoice
	name := ""
	for _, r := range rows {
		if r.Activity != "manufacturing" {
			continue
		}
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
