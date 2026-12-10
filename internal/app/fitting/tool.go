package fitting

import (
	"context"
	"errors"
	"fmt"
	json "github.com/goccy/go-json"
	"math"
	"net/http"
	"strconv"
	"strings"
	"time"

	"evesynapse/internal/app/module"
	db "evesynapse/internal/db/sqlc"
	"evesynapse/internal/esi"
	"evesynapse/internal/fit"
	"evesynapse/internal/fitview"
	"evesynapse/internal/itemsheet"
	"evesynapse/internal/logging"
)

// fitEditorView is the editor chrome around the workbench.
type fitEditorView struct {
	PilotID int64
	Pilots  []module.CharLink // the user's characters; the template adds All V
	// CloneID/Clones feed the Clone dropdown next to the pilot
	// picker (copied from the initial Sim; the dropdown itself
	// lives in the chrome so it survives workbench re-renders).
	CloneID     int64
	Clones      []fitview.FitCloneOption
	EVECharID   int64 // active character: the Save-to-EVE target (0 = none)
	EVECharName string
	Description string   // fit metadata, editable in the header, autosaved
	Tags        string   // comma-separated for the header field; stored as an array
	TagList     []string // the same tags one by one, shown as chips
	TagsList    []string
	IsPublic    bool
	ShareToken  string // the saved fit's link-only share token, "" for none
	Sim         *fitview.FitSimView
	LocalID     int64    // saved fit currently open (0 = unsaved)
	Notes       []string // import notes ("couldn't place ..."), shown once
	// Anonymous serves the editor without a session: All-V
	// skills, no pilots, no save controls, and a sign-in note.
	Anonymous bool
	// AnonFits is the anonymous creator's shared fits, from
	// their history cookie.
	AnonFits []anonFitEntry
	// ShareCard is the editor's Share dialog. It points at the
	// open fit's public page when the fit is saved and public;
	// otherwise it waits for a share link (fit.js retargets it).
	ShareCard *module.ShareCard
}

// fitSimRequest is the simulate/save/export request body: the fit
// document plus (for simulate) the pilot to compute for.
type fitSimRequest struct {
	fitview.FitDoc
	Pilot int64 `json:"pilot"`
	Clone int64 `json:"clone"` // jump clone ID; 0 = active clone
}

// readFitRequest decodes a fit JSON body (bounded) and sanitizes
// the document.
func readFitRequest(w http.ResponseWriter, r *http.Request) (fitSimRequest, bool) {
	var req fitSimRequest
	body := http.MaxBytesReader(w, r.Body, 256<<10)
	if err := json.NewDecoder(body).Decode(&req); err != nil {
		http.Error(w, "That fitting couldn't be read.", http.StatusBadRequest)
		return req, false
	}
	fitview.SanitizeFitDoc(&req.FitDoc)
	return req, true
}

// handleFitSimulate serves POST /fittings/simulate/: run the
// engine for the posted fit and return the workbench fragment.
func (app *tool) handleFitSimulate(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	req, ok := readFitRequest(w, r)
	if !ok {
		return
	}
	userID := app.deps.UserID(ctx)

	pilotLabel := "All V"
	if req.Pilot != 0 {
		label, owned := app.fitPilotLabel(ctx, userID, req.Pilot)
		if !owned {
			http.Error(w, "That pilot isn't one of your characters.", http.StatusBadRequest)
			return
		}
		pilotLabel = label
	}
	view := app.deps.FitBuilder().BuildFitSimView(ctx, &req.FitDoc, req.Pilot, pilotLabel, req.Clone)
	if !app.deps.FitHologram(ctx) {
		view = view.WithStaticHologram()
	}
	app.deps.RenderFragment(w, "fittings.html", "fit-workbench", view)
}

// handleFitChargeStats serves POST /fittings/charge-stats/?weapon=:
// each charge the weapon takes, with its DPS, reach and tracking or
// explosion radius in the posted fit (the charge drawer's rows).
func (app *tool) handleFitChargeStats(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	weapon, _ := strconv.ParseInt(r.URL.Query().Get("weapon"), 10, 64)
	req, ok := readFitRequest(w, r)
	if !ok {
		return
	}
	if req.Pilot != 0 {
		if _, owned := app.fitPilotLabel(ctx, app.deps.UserID(ctx), req.Pilot); !owned {
			http.Error(w, "That pilot isn't one of your characters.", http.StatusBadRequest)
			return
		}
	}
	if weapon <= 0 {
		writeFitJSON(w, []fitview.FitChargeStat{})
		return
	}
	writeFitJSON(w, app.fv.FitChargeStats(ctx, &req.FitDoc, req.Pilot, req.Clone, weapon))
}

// fitDamageRequest is POST /fittings/damage/'s body: the fit, as the
// simulator posts it, and the damage modeler's target.
type fitDamageRequest struct {
	fitSimRequest
	Target struct {
		fit.Target
		AtKm float64 `json:"at"` // where the reading starts
	} `json:"target"`
}

// handleFitDamage serves POST /fittings/damage/: the damage-at-range
// chart's curve against a target the visitor describes (signature,
// speeds and headings, hit points), for the posted fit.
func (app *tool) handleFitDamage(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	var req fitDamageRequest
	body := http.MaxBytesReader(w, r.Body, 256<<10)
	if err := json.NewDecoder(body).Decode(&req); err != nil {
		http.Error(w, "That fitting couldn't be read.", http.StatusBadRequest)
		return
	}
	fitview.SanitizeFitDoc(&req.FitDoc)
	if req.Pilot != 0 {
		if _, owned := app.fitPilotLabel(ctx, app.deps.UserID(ctx), req.Pilot); !owned {
			http.Error(w, "That pilot isn't one of your characters.", http.StatusBadRequest)
			return
		}
	}
	in := req.Target
	clamp := func(v, lo, hi float64) float64 {
		if math.IsNaN(v) {
			return lo
		}
		return math.Max(lo, math.Min(hi, v))
	}
	t := fit.Target{
		Signature:    clamp(in.Signature, 1, 100000),
		Velocity:     clamp(in.Velocity, 0, 100000),
		Heading:      clamp(in.Heading, -360, 360),
		SelfVelocity: clamp(in.SelfVelocity, 0, 100000),
		SelfHeading:  clamp(in.SelfHeading, -360, 360),
		HP:           clamp(in.HP, 0, 1e9),
	}
	data := app.fv.FitDamageCustom(ctx, &req.FitDoc, req.Pilot, req.Clone, t, clamp(in.AtKm, 0, 300))
	if data == nil {
		writeFitJSON(w, struct{}{})
		return
	}
	writeFitJSON(w, data)
}

// fitTankRequest is POST /fittings/tank/'s body: the fit, as the
// simulator posts it, and the damage it is put under.
type fitTankRequest struct {
	fitSimRequest
	Tank struct {
		Source string        `json:"source"` // omni, ammo, fit or custom
		Ammo   int64         `json:"ammo"`
		Fit    int64         `json:"fit"` // a saved fit: the visitor's own, or a public one
		Mix    fit.DamageMix `json:"mix"`
		DPS    float64       `json:"dps"` // 0: the attacking fit's own, or this fit's
	} `json:"tank"`
}

// handleFitTank serves POST /fittings/tank/: the tank-under-fire
// chart's data for the posted fit against an even mix, an ammo type,
// a saved fit's damage or a custom mix.
func (app *tool) handleFitTank(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	var req fitTankRequest
	body := http.MaxBytesReader(w, r.Body, 256<<10)
	if err := json.NewDecoder(body).Decode(&req); err != nil {
		http.Error(w, "That fitting couldn't be read.", http.StatusBadRequest)
		return
	}
	fitview.SanitizeFitDoc(&req.FitDoc)
	userID := app.deps.UserID(ctx)
	if req.Pilot != 0 {
		if _, owned := app.fitPilotLabel(ctx, userID, req.Pilot); !owned {
			http.Error(w, "That pilot isn't one of your characters.", http.StatusBadRequest)
			return
		}
	}
	in := req.Tank
	clamp := func(v float64) float64 {
		if math.IsNaN(v) || v < 0 {
			return 0
		}
		return math.Min(v, 1e6)
	}
	input := fitview.FitTankInput{Source: in.Source, Ammo: in.Ammo, DPS: clamp(in.DPS),
		Mix: fit.DamageMix{EM: clamp(in.Mix.EM), Thermal: clamp(in.Mix.Thermal), Kinetic: clamp(in.Mix.Kinetic), Explosive: clamp(in.Mix.Explosive)}}
	if in.Source == "fit" && in.Fit > 0 {
		var raw, name string
		if row, err := app.queries.GetLocalFitting(ctx, db.GetLocalFittingParams{ID: in.Fit, UserID: userID}); userID > 0 && err == nil {
			raw, name = row.ItemsJson, row.Name
		} else if row, err := app.queries.GetPublicFitting(ctx, in.Fit); err == nil {
			raw, name = row.ItemsJson, row.Name
		}
		var other fitview.FitDoc
		if raw != "" && json.Unmarshal([]byte(raw), &other) == nil {
			fitview.SanitizeFitDoc(&other)
			input.Fit, input.FitName = &other, name
		}
	}
	data, why := app.fv.FitTankCustom(ctx, &req.FitDoc, req.Pilot, req.Clone, input)
	if data == nil {
		writeFitJSON(w, map[string]string{"error": why})
		return
	}
	writeFitJSON(w, data)
}

// handleFitClonesJSON serves GET /fittings/clones.json: the
// Clone dropdown options for one pilot (active clone plus jump
// clones). Lets the editor refresh the dropdown when the pilot
// picker changes without a full page load.
func (app *tool) handleFitClonesJSON(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	userID := app.deps.UserID(ctx)
	pilotID, _ := strconv.ParseInt(r.URL.Query().Get("pilot"), 10, 64)
	if _, owned := app.fitPilotLabel(ctx, userID, pilotID); !owned {
		writeFitJSON(w, map[string]any{"ok": false, "error": "That pilot isn't one of your characters."})
		return
	}
	_, effectiveClone, clones, note := app.deps.FitBuilder().FitPilotImplants(ctx, pilotID, 0)
	opts := make([]map[string]any, 0, len(clones))
	for _, c := range clones {
		label := c.Name
		if c.Implants > 0 {
			label = fmt.Sprintf("%s (%d)", c.Name, c.Implants)
		}
		opts = append(opts, map[string]any{"id": c.ID, "name": label})
	}
	writeFitJSON(w, map[string]any{"ok": true, "clones": opts, "clone": effectiveClone, "note": note})
}

// fitPilotLabel resolves a pilot character ID to its name when
// it belongs to the signed-in user.
func (app *tool) fitPilotLabel(ctx context.Context, userID, pilotID int64) (string, bool) {
	if userID == 0 || pilotID == 0 {
		return "", false
	}
	chars, err := app.queries.ListCharactersByUser(ctx, userID)
	if err != nil {
		logging.Errorf("fittings sim: list characters for user %d: %v", userID, err)
		return "", false
	}
	for _, ch := range chars {
		if ch.CharacterID == pilotID {
			return ch.Name, true
		}
	}
	return "", false
}

// pickFilter is the picker's pilot filter: the pilot whose skills
// "Usable by pilot" checks, when the signed-in account owns them.
type pickFilter struct {
	app        *tool
	ctx        context.Context
	pilotID    int64
	usableOnly bool
}

// newPickFilter reads the pilot and usable query parameters; a pilot
// the account does not own counts as none.
func (app *tool) newPickFilter(r *http.Request) *pickFilter {
	ctx := r.Context()
	q := r.URL.Query()
	pilotID, _ := strconv.ParseInt(q.Get("pilot"), 10, 64)
	usableOnly := q.Get("usable") == "1" && pilotID > 0 && app.deps.UserID(ctx) > 0
	if pilotID > 0 {
		if _, owned := app.fitPilotLabel(ctx, app.deps.UserID(ctx), pilotID); !owned {
			pilotID = 0
			usableOnly = false
		}
	}
	return &pickFilter{app: app, ctx: ctx, pilotID: pilotID, usableOnly: usableOnly}
}

// canUse answers, for the rows given, whether the pilot can
// actually use each: every skill requirement (transitively) met by
// their levels. Nil when that can't be told (skills not warmed).
func (pf *pickFilter) canUse(rows []module.SuggestItem) func(int64) bool {
	app, ctx, pilotID := pf.app, pf.ctx, pf.pilotID
	var skills esi.Skills
	if !app.deps.LoadCorpSnapshot(ctx, pilotID, esi.SnapSkills, &skills) {
		return nil
	}
	levels := fitview.ActiveSkillLevels(skills)
	ids := make([]int64, 0, len(rows))
	for _, row := range rows {
		ids = append(ids, row.ID)
	}
	// Requirement closure over a few rounds (module -> skill -> skill).
	reqs := make(map[int64][]db.SdeRequirement)
	pending := ids
	for round := 0; round < 4 && len(pending) > 0; round++ {
		batch, err := app.queries.ListSDERequirementsByTypes(ctx, pending)
		if err != nil {
			logging.Errorf("fittings picker: requirements: %v", err)
			return nil
		}
		var next []int64
		seen := make(map[int64]bool)
		for _, b := range batch {
			reqs[b.TypeID] = append(reqs[b.TypeID], b)
			if !seen[b.SkillTypeID] {
				seen[b.SkillTypeID] = true
				next = append(next, b.SkillTypeID)
			}
		}
		pending = next
	}
	usable := func(typeID int64) bool {
		seen := make(map[int64]bool)
		queue := []int64{typeID}
		for len(queue) > 0 {
			id := queue[0]
			queue = queue[1:]
			if seen[id] {
				continue
			}
			seen[id] = true
			for _, req := range reqs[id] {
				if int64(levels[req.SkillTypeID]) < req.Level {
					return false
				}
				queue = append(queue, req.SkillTypeID)
			}
		}
		return true
	}
	return usable
}

// filter keeps the rows the pilot can use when "Usable by pilot" is on.
func (pf *pickFilter) filter(rows []module.SuggestItem) []module.SuggestItem {
	if !pf.usableOnly || len(rows) == 0 {
		return rows
	}
	usable := pf.canUse(rows)
	if usable == nil {
		return rows // skills not warmed yet: don't hide everything
	}
	out := rows[:0]
	for _, row := range rows {
		if usable(row.ID) {
			out = append(out, row)
		}
	}
	return out
}

// handleFitPickerJSON serves GET /fittings/picker.json: the
// editor's item feeds (ships, slot families, drones, charges, or
// the shared marketable pool), all local SDE reads.
func (app *tool) handleFitPickerJSON(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	q := r.URL.Query()
	family := q.Get("family")
	query := q.Get("q")
	meta, _ := strconv.ParseInt(q.Get("meta"), 10, 64)
	pf := app.newPickFilter(r)
	pilotID := pf.pilotID
	pilotCanUse := pf.canUse
	usableByPilot := pf.filter

	slotKinds := []struct {
		family string
		effect int64
		kind   string
		lim    int64
	}{
		{fitview.FitFamilyHigh, fit.EffectHiPower, "high", 8},
		{fitview.FitFamilyMedium, fit.EffectMedPower, "medium", 8},
		{fitview.FitFamilyLow, fit.EffectLoPower, "low", 8},
		{fitview.FitFamilyRig, fit.EffectRigSlot, "rig", 6},
		{fitview.FitFamilySubsystem, fit.EffectSubsystemSlot, "subsystem", 6},
	}
	querySlotFamily := func(family, kind string, lim int64) []module.SuggestItem {
		effectID := fitview.FitSlotEffectByFamily[family]
		rows, err := app.queries.ListFitSlotTypes(ctx, db.ListFitSlotTypesParams{
			EffectID: effectID, Q: query, Lim: lim, Meta: meta,
		})
		if err != nil {
			logging.Errorf("fittings picker: family %s: %v", family, err)
			return nil
		}
		out := make([]module.SuggestItem, 0, len(rows))
		for _, row := range rows {
			out = append(out, module.SuggestItem{ID: row.TypeID, Name: row.Name, Label: row.GroupName, Kind: kind})
		}
		return out
	}

	// A query that finds nothing as typed is read once more with its
	// misspellings fixed (the app's static data typo tolerance).
	retried := false
	retry := func(found int) bool {
		if retried || found > 0 || strings.TrimSpace(query) == "" {
			return false
		}
		retried = true
		fix, ok := app.deps.CorrectSearch(query)
		if ok {
			query = fix
		}
		return ok
	}
	out := []module.SuggestItem{}
pick:
	for {
		out = out[:0]
		switch {
		case family == "all":
			// Unified search: ships plus every module family, grouped
			// by kind client-side, then other market items for the
			// cargo hold. Charges go to the hold here: without a
			// fitted weapon they cannot be placed.
			if rows, err := app.queries.SuggestSDEShips(ctx, db.SuggestSDEShipsParams{Q: query, Lim: 6}); err == nil {
				for _, row := range rows {
					out = append(out, module.SuggestItem{ID: row.TypeID, Name: row.Name, Label: row.GroupName, Kind: "ship"})
				}
			} else {
				logging.Errorf("fittings picker: ships: %v", err)
			}
			for _, sk := range slotKinds {
				out = append(out, querySlotFamily(sk.family, sk.kind, sk.lim)...)
			}
			if rows, err := app.queries.ListFitDroneTypes(ctx, db.ListFitDroneTypesParams{Q: query, Lim: 6, Meta: meta}); err == nil {
				for _, row := range rows {
					out = append(out, module.SuggestItem{ID: row.TypeID, Name: row.Name, Label: row.GroupName, Kind: "drone"})
				}
			} else {
				logging.Errorf("fittings picker: drones: %v", err)
			}
			if rows, err := app.queries.ListFitFighterTypes(ctx, db.ListFitFighterTypesParams{Q: query, Lim: 6, Meta: meta}); err == nil {
				for _, row := range rows {
					out = append(out, module.SuggestItem{ID: row.TypeID, Name: row.Name, Label: row.GroupName, Kind: "fighter"})
				}
			} else {
				logging.Errorf("fittings picker: fighters: %v", err)
			}
			// Anything else on the market goes in the cargo hold:
			// boosters, paste, cap charges. Items listed above stay
			// in their own group.
			seen := make(map[int64]bool, len(out))
			for _, it := range out {
				seen[it.ID] = true
			}
			for _, it := range app.cargoRows(ctx, query, 0, 8) {
				if !seen[it.ID] {
					out = append(out, it)
				}
			}
		case family == "module":
			// The explorer's Modules filter: the five slot families.
			for _, sk := range slotKinds {
				out = append(out, querySlotFamily(sk.family, sk.kind, sk.lim)...)
			}
		case family == "ship":
			rows, err := app.queries.SuggestSDEShips(ctx, db.SuggestSDEShipsParams{Q: query, Lim: 12})
			if err != nil {
				logging.Errorf("fittings picker: ships: %v", err)
				break
			}
			for _, row := range rows {
				out = append(out, module.SuggestItem{ID: row.TypeID, Name: row.Name, Label: row.GroupName, Kind: "ship"})
			}
		case family == fitview.FitFamilyDrone:
			rows, err := app.queries.ListFitDroneTypes(ctx, db.ListFitDroneTypesParams{Q: query, Lim: 25, Meta: meta})
			if err != nil {
				logging.Errorf("fittings picker: drones: %v", err)
				break
			}
			for _, row := range rows {
				out = append(out, module.SuggestItem{ID: row.TypeID, Name: row.Name, Label: row.GroupName, Kind: "drone"})
			}
			// The Drones filter holds fighters too.
			if rows, err := app.queries.ListFitFighterTypes(ctx, db.ListFitFighterTypesParams{Q: query, Lim: 10, Meta: meta}); err == nil {
				for _, row := range rows {
					out = append(out, module.SuggestItem{ID: row.TypeID, Name: row.Name, Label: row.GroupName, Kind: "fighter"})
				}
			} else {
				logging.Errorf("fittings picker: fighters: %v", err)
			}
		case family == fitview.FitFamilyFighter:
			rows, err := app.queries.ListFitFighterTypes(ctx, db.ListFitFighterTypesParams{Q: query, Lim: 25, Meta: meta})
			if err != nil {
				logging.Errorf("fittings picker: fighters: %v", err)
				break
			}
			for _, row := range rows {
				out = append(out, module.SuggestItem{ID: row.TypeID, Name: row.Name, Label: row.GroupName, Kind: "fighter"})
			}
		case family == "implant":
			// One slot's implants. Every one lists; those the pilot
			// can't use yet are marked rather than hidden.
			slot, _ := strconv.ParseInt(q.Get("slot"), 10, 64)
			if slot == 0 && strings.TrimSpace(query) != "" {
				// No slot named: implants by name, for the explorer's
				// Implants filter (each row carries its slot).
				rows, err := app.queries.SearchFitBrowseTypes(ctx, db.SearchFitBrowseTypesParams{Family: "implant", Q: query, Meta: meta, Lim: 40})
				if err != nil {
					logging.Errorf("fittings picker: implants: %v", err)
				}
				for _, row := range rows {
					out = append(out, module.SuggestItem{ID: row.TypeID, Name: row.Name, Label: row.GroupName, Kind: "implant"})
				}
				break
			}
			if slot < 1 || slot > fitview.FitImplantSlots {
				break
			}
			rows, err := app.queries.ListFitImplantTypes(ctx, db.ListFitImplantTypesParams{Slot: slot, Q: query, Lim: 60})
			if err != nil {
				logging.Errorf("fittings picker: implants: %v", err)
				break
			}
			for _, row := range rows {
				out = append(out, module.SuggestItem{ID: row.TypeID, Name: row.Name, Label: row.GroupName, Kind: "implant"})
			}
			if _, owned := app.fitPilotLabel(ctx, app.deps.UserID(ctx), pilotID); owned && len(out) > 0 {
				if usable := pilotCanUse(out); usable != nil {
					for i := range out {
						out[i].Missing = !usable(out[i].ID)
					}
				}
			}
			if retry(len(out)) {
				continue pick
			}
			app.writePickRows(w, r, out)
			return
		case family == "charge":
			weaponID, _ := strconv.ParseInt(q.Get("weapon"), 10, 64)
			if weaponID > 0 {
				needle := strings.ToLower(strings.TrimSpace(query))
				for _, row := range app.deps.FitBuilder().FitChargeCandidates(ctx, weaponID) {
					if needle != "" && !strings.Contains(strings.ToLower(row.Name), needle) {
						continue
					}
					out = append(out, module.SuggestItem{ID: row.TypeID, Name: row.Name, Kind: "charge"})
				}
				break
			}
			// No weapon named: charges by name, for the Charges filter.
			if strings.TrimSpace(query) == "" {
				break
			}
			rows, err := app.queries.SearchFitBrowseTypes(ctx, db.SearchFitBrowseTypesParams{Family: "charge", Q: query, Meta: meta, Lim: 40})
			if err != nil {
				logging.Errorf("fittings picker: charges: %v", err)
				break
			}
			for _, row := range rows {
				out = append(out, module.SuggestItem{ID: row.TypeID, Name: row.Name, Label: row.GroupName, Kind: "charge"})
			}
		case family == "any":
			// The Cargo filter: what a combat pilot carries (the cargo
			// Browse tree's types), never blueprints, skills or ore.
			out = append(out, app.cargoRows(ctx, query, meta, 25)...)
		default:
			if _, isSlot := fitview.FitSlotEffectByFamily[family]; isSlot {
				out = append(out, querySlotFamily(family, family, 25)...)
				break
			}
			app.deps.WriteSuggest(w, usableByPilot(app.deps.SuggestTypes(ctx, query, "market", 12)))
			return
		}
		if retry(len(out)) {
			continue pick
		}
		break
	}
	app.writePickRows(w, r, usableByPilot(out))
}

// cargoRows searches the cargo Browse tree's types by name: the cargo
// hold's search, in the Cargo filter and in the unified search.
func (app *tool) cargoRows(ctx context.Context, query string, meta, lim int64) []module.SuggestItem {
	rows, err := app.queries.SearchFitBrowseTypes(ctx, db.SearchFitBrowseTypesParams{Family: "cargo", Q: query, Meta: meta, Lim: lim})
	if err != nil {
		logging.Errorf("fittings picker: cargo: %v", err)
		return nil
	}
	out := make([]module.SuggestItem, 0, len(rows))
	for _, row := range rows {
		out = append(out, module.SuggestItem{ID: row.TypeID, Name: row.Name, Label: row.GroupName, Kind: "cargo"})
	}
	return out
}

// pickRow is one row of the editor's item feeds: the suggestion
// plus what the row says about the item before it is fitted.
type pickRow struct {
	module.SuggestItem
	fitview.FitPickStat
}

// writePickRows answers the editor's item feeds. Every row but a
// hull carries its fitting cost, headline figure, tier and price,
// read for the whole result list at once.
func (app *tool) writePickRows(w http.ResponseWriter, r *http.Request, rows []module.SuggestItem) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.Header().Set("Cache-Control", "private, max-age=30")
	_ = json.NewEncoder(w).Encode(app.pickRows(r, rows))
}

// pickRows joins each row with its fitting facts (tier, CPU,
// powergrid, headline figure, price) in one batch read.
func (app *tool) pickRows(r *http.Request, rows []module.SuggestItem) []pickRow {
	ids := make([]int64, 0, len(rows))
	for _, row := range rows {
		if row.Kind != "ship" {
			ids = append(ids, row.ID)
		}
	}
	ship, _ := strconv.ParseInt(r.URL.Query().Get("ship"), 10, 64)
	stats := app.deps.FitBuilder().FitPickStats(r.Context(), ids, ship)
	out := make([]pickRow, 0, len(rows))
	for _, row := range rows {
		pr := pickRow{SuggestItem: row}
		if row.Kind != "ship" {
			pr.FitPickStat = stats[row.ID]
		}
		out = append(out, pr)
	}
	return out
}

// browseGroup is one market group row of the Browse tree.
type browseGroup struct {
	ID    int64  `json:"id"`
	Name  string `json:"name"`
	Count int32  `json:"count"`
	Icon  int64  `json:"icon,omitempty"` // the type whose icon stands for the group
}

// handleFitBrowseJSON serves GET /fittings/browse.json: one level of
// a family's Browse tree (schema 142: a slot family, drones with
// fighters, charges, hulls or implants; "module" joins the slot
// families and "all" every one but hulls and implants), the subgroups of
// ?group= (0 = the top) and the types listed directly in it, each
// with the picker's facts. Two keyed reads, at most 200 rows each.
func (app *tool) handleFitBrowseJSON(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	q := r.URL.Query()
	family := q.Get("family")
	if family == "any" {
		family = "cargo" // the Cargo filter reads the cargo tree
	}
	group, _ := strconv.ParseInt(q.Get("group"), 10, 64)
	meta, _ := strconv.ParseInt(q.Get("meta"), 10, 64)
	out := struct {
		Groups []browseGroup `json:"groups"`
		Types  []pickRow     `json:"types"`
	}{Groups: []browseGroup{}, Types: []pickRow{}}
	// kinds (Fittable only) names the slot families with a free slot:
	// the groups then count only those and drop out when they hold none.
	if raw := q.Get("kinds"); raw != "" {
		groups, err := app.queries.ListFitBrowseGroupsFor(ctx, db.ListFitBrowseGroupsForParams{Families: browseKinds(raw), Family: family, ParentGroupID: group})
		if err != nil {
			logging.Errorf("fittings browse: fittable groups: %v", err)
		}
		for _, g := range groups {
			out.Groups = append(out.Groups, browseGroup{ID: g.MarketGroupID, Name: g.Name, Count: g.TypeCount, Icon: g.IconTypeID})
		}
	} else {
		groups, err := app.queries.ListFitBrowseGroups(ctx, db.ListFitBrowseGroupsParams{Family: family, ParentGroupID: group})
		if err != nil {
			logging.Errorf("fittings browse: groups: %v", err)
		}
		for _, g := range groups {
			out.Groups = append(out.Groups, browseGroup{ID: g.MarketGroupID, Name: g.Name, Count: g.TypeCount, Icon: g.IconTypeID})
		}
	}
	if group > 0 {
		rows, err := app.queries.ListFitBrowseTypes(ctx, db.ListFitBrowseTypesParams{Family: family, MarketGroupID: group, Meta: meta})
		if err != nil {
			logging.Errorf("fittings browse: types: %v", err)
		}
		items := make([]module.SuggestItem, 0, len(rows))
		for _, row := range rows {
			items = append(items, module.SuggestItem{ID: row.TypeID, Name: row.Name, Label: row.GroupName, Kind: row.Family})
		}
		out.Types = app.pickRows(r, app.newPickFilter(r).filter(items))
	}
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.Header().Set("Cache-Control", "private, max-age=30")
	_ = json.NewEncoder(w).Encode(out)
}

// browseKinds reads the Browse tree's kinds parameter: the slot
// families, comma separated, that Fittable only keeps. Unknown names
// are dropped.
func browseKinds(raw string) []string {
	var out []string
	for _, k := range strings.Split(raw, ",") {
		switch k {
		case fitview.FitFamilyHigh, fitview.FitFamilyMedium, fitview.FitFamilyLow, fitview.FitFamilyRig,
			fitview.FitFamilySubsystem, fitview.FitFamilyDrone, fitview.FitFamilyFighter:
			out = append(out, k)
		}
	}
	return out
}

// handleFitSave serves POST /fittings/save/: create or update one
// of the user's local fittings. The editor autosaves through this
// same path: id 0 upserts the user's single draft row (never
// spawning duplicates), id > 0 updates that row, and promote flips
// a draft into a named fit when the Save button names it.
// Description and tags ride inside the fit document; is_public is
// the community-fit flag (drafts are never public).
func (app *tool) handleFitSave(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	userID := app.deps.UserID(ctx)
	if userID == 0 {
		http.Error(w, "Sign in before saving a fit.", http.StatusForbidden)
		return
	}
	var req struct {
		ID          int64  `json:"id"`
		Name        string `json:"name"`
		Description string `json:"description"`
		Tags        string `json:"tags"`
		IsPublic    bool   `json:"isPublic"`
		Promote     bool   `json:"promote"`
		// ShareLink gives the saved fit a link-only page: anyone
		// with the link sees it, the public browser never lists it.
		ShareLink bool           `json:"shareLink"`
		Fit       fitview.FitDoc `json:"fit"`
	}
	body := http.MaxBytesReader(w, r.Body, 256<<10)
	if err := json.NewDecoder(body).Decode(&req); err != nil {
		http.Error(w, "That fitting couldn't be read.", http.StatusBadRequest)
		return
	}
	fitview.SanitizeFitDoc(&req.Fit)
	if req.Fit.ShipTypeID <= 0 {
		http.Error(w, "Pick a ship before saving the fit.", http.StatusBadRequest)
		return
	}
	name := strings.TrimSpace(req.Name)
	if name == "" {
		name = strings.TrimSpace(req.Fit.Name)
	}
	if name == "" {
		name = "Unnamed fit"
	}
	if len(name) > 120 {
		name = name[:120]
	}
	description := strings.TrimSpace(req.Description)
	if len(description) > 500 {
		description = description[:500]
	}
	req.Fit.Name = name
	req.Fit.Description = description
	req.Fit.Tags = fitview.ParseFitTags(req.Tags)
	raw, err := json.Marshal(req.Fit)
	if err != nil {
		http.Error(w, "That fitting couldn't be saved.", http.StatusBadRequest)
		return
	}
	now := time.Now().UTC()

	id := req.ID
	isDraft := false
	isPublic := false
	if id > 0 {
		row, err := app.queries.GetLocalFitting(ctx, db.GetLocalFittingParams{ID: id, UserID: userID})
		if err != nil {
			http.Error(w, "That saved fit couldn't be found.", http.StatusNotFound)
			return
		}
		isDraft = row.IsDraft
		if isDraft && req.Promote && name != "Unnamed fit" {
			isDraft = false // the Save button names the draft: it becomes a real fit
		}
		if !isDraft {
			isPublic = req.IsPublic
			if !app.deps.ModuleEnabled("publicfits") {
				// Making a fit public is the Public Fits module's surface;
				// without it a saved fit keeps the flag it had.
				isPublic = row.IsPublic
			}
		}
		if err := app.queries.UpdateLocalFitting(ctx, db.UpdateLocalFittingParams{
			Name: name, ShipTypeID: req.Fit.ShipTypeID, ItemsJson: string(raw),
			IsPublic: isPublic, IsDraft: isDraft, UpdatedAt: now, ID: id, UserID: userID,
		}); err != nil {
			logging.Errorf("fittings save: update %d: %v", id, err)
			http.Error(w, "That fitting couldn't be saved.", http.StatusInternalServerError)
			return
		}
	} else if draft, derr := app.queries.GetUserDraftFitting(ctx, userID); derr == nil {
		// Autosave reuses the one draft row; it never spawns
		// duplicates.
		id = draft.ID
		if err := app.queries.UpdateLocalFitting(ctx, db.UpdateLocalFittingParams{
			Name: name, ShipTypeID: req.Fit.ShipTypeID, ItemsJson: string(raw),
			IsPublic: false, IsDraft: true, UpdatedAt: now, ID: id, UserID: userID,
		}); err != nil {
			logging.Errorf("fittings save: update draft %d: %v", id, err)
			http.Error(w, "That fitting couldn't be saved.", http.StatusInternalServerError)
			return
		}
		isDraft = true
	} else {
		isDraft = !(req.Promote && name != "Unnamed fit")
		if !isDraft {
			isPublic = req.IsPublic && app.deps.ModuleEnabled("publicfits")
		}
		row, err := app.queries.CreateLocalFitting(ctx, db.CreateLocalFittingParams{
			UserID: userID, Name: name, ShipTypeID: req.Fit.ShipTypeID,
			ItemsJson: string(raw), IsPublic: isPublic, IsDraft: isDraft,
			CreatedAt: now, UpdatedAt: now,
		})
		if err != nil {
			logging.Errorf("fittings save: create: %v", err)
			http.Error(w, "That fitting couldn't be saved.", http.StatusInternalServerError)
			return
		}
		id = row.ID
	}
	// The browser's max-price filter and sorts read the stored
	// figure, priced here at write time from the unified pricing store.
	// Unknown reads as 0, which also clears any stale figure.
	if err := app.queries.SetLocalFittingPrice(ctx, db.SetLocalFittingPriceParams{
		TotalPrice: app.deps.FitBuilder().FitDocPrice(ctx, &req.Fit), ID: id, UserID: userID,
	}); err != nil {
		logging.Errorf("fittings save: price %d: %v", id, err)
	}
	shareToken := ""
	if req.ShareLink && !isDraft && app.deps.ModuleEnabled("publicfits") {
		token, err := newFitShareToken()
		if err == nil {
			shareToken, err = app.queries.EnsureFittingShareToken(ctx, db.EnsureFittingShareTokenParams{Token: token, ID: id, UserID: userID})
		}
		if err != nil {
			logging.Errorf("fittings save: share link %d: %v", id, err)
			http.Error(w, "That fit couldn't be shared.", http.StatusInternalServerError)
			return
		}
	}
	// A public or link-shared fit's page is built now, on its
	// owner's request, never on a visitor's.
	if (isPublic || shareToken != "") && !isDraft && app.deps.ModuleEnabled("publicfits") {
		app.deps.StorePublicFitPageNow(ctx, id)
	}
	out := map[string]any{"id": id, "savedAt": rfc3339(now), "isDraft": isDraft}
	if shareToken != "" {
		out["shareUrl"] = "/fittings/share/" + shareToken + "/"
	}
	writeFitJSON(w, out)
}

// writeFitJSON answers a fitting-editor JSON endpoint.
// handleFitShipStatsJSON answers the lock time modeler's ship pick: a
// ship type's own signature and scan resolution from the static data,
// with no fit on it. A type without both reads as not found.
func (app *tool) handleFitShipStatsJSON(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	id, _ := strconv.ParseInt(r.URL.Query().Get("ship"), 10, 64)
	if id <= 0 {
		http.NotFound(w, r)
		return
	}
	rows, err := app.queries.ListSDETypeAttributes(ctx, id)
	if err != nil {
		logging.Errorf("fittings ship stats %d: %v", id, err)
		http.Error(w, "ship data unavailable", http.StatusInternalServerError)
		return
	}
	var sig, scan float64
	for _, a := range rows {
		switch a.AttributeID {
		case fit.AttrSignatureRadius:
			sig = a.Value
		case fit.AttrScanResolution:
			scan = a.Value
		}
	}
	if sig <= 0 || scan <= 0 {
		http.NotFound(w, r)
		return
	}
	name := app.deps.CachedTypeNames(ctx, []int64{id})[id]
	writeFitJSON(w, map[string]any{"id": id, "name": name, "sig": sig, "scanRes": scan})
}

func writeFitJSON(w http.ResponseWriter, v any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	_ = json.NewEncoder(w).Encode(v)
}

// esiFittingItem is one line of POST /characters/{id}/fittings/.
type esiFittingItem struct {
	Flag     string `json:"flag"`
	Quantity int64  `json:"quantity"`
	TypeID   int64  `json:"type_id"`
}

// esiFittingBody is POST /characters/{id}/fittings/ (201 answers
// {"fitting_id": ...}).
type esiFittingBody struct {
	Description string           `json:"description"`
	Items       []esiFittingItem `json:"items"`
	Name        string           `json:"name"`
	ShipTypeID  int64            `json:"ship_type_id"`
}

// fitESIFlagFamilies maps editor families to their ESI slot-flag
// prefix and slot count. Drones and cargo ride unindexed flags.
var fitESIFlagFamilies = []struct {
	family string
	prefix string
	slots  int
	label  string
}{
	{fitview.FitFamilyHigh, "HiSlot", 8, "high-slot"},
	{fitview.FitFamilyMedium, "MedSlot", 8, "mid-slot"},
	{fitview.FitFamilyLow, "LoSlot", 8, "low-slot"},
	{fitview.FitFamilyRig, "RigSlot", 3, "rig"},
	{fitview.FitFamilySubsystem, "SubSystemSlot", 4, "subsystem"},
}

// fitESIFittingBody maps the editor document to the ESI fitting
// body: one flag per fitted module instance (HiSlot0-7 and
// friends), charges riding the same flag as their weapon's slot,
// drones to DroneBay and cargo to Cargo. Items beyond the family's
// slot count are an error, ESI has no flag for them, so the
// handler reports it instead of silently dropping them.
func fitESIFittingBody(name string, doc *fitview.FitDoc, familyOf map[int64]string) (esiFittingBody, error) {
	body := esiFittingBody{
		Description: "Created by EveSynapse (https://github.com/natemsz/evesynapse)",
		Name:        name,
		ShipTypeID:  doc.ShipTypeID,
	}
	type placed struct{ id, ownCharge int64 }
	byFamily := map[string][]placed{}
	for _, it := range doc.Items {
		switch it.FamilyIn(familyOf) {
		case fitview.FitFamilyHigh, fitview.FitFamilyMedium, fitview.FitFamilyLow, fitview.FitFamilyRig, fitview.FitFamilySubsystem:
			for i := 0; i < it.Qty; i++ {
				p := placed{id: it.TypeID}
				if i < len(it.Charges) {
					p.ownCharge = it.Charges[i]
				}
				byFamily[it.FamilyIn(familyOf)] = append(byFamily[it.FamilyIn(familyOf)], p)
			}
		}
	}
	// Weapon slots first: charges need the flag of their weapon.
	weaponFlag := map[int64]string{}
	for _, ff := range fitESIFlagFamilies {
		ids := byFamily[ff.family]
		if len(ids) > ff.slots {
			return body, fmt.Errorf("%d %s modules don't fit in %d %s slots; remove %d first",
				len(ids), ff.label, ff.slots, ff.label, len(ids)-ff.slots)
		}
		for i, p := range ids {
			flag := fmt.Sprintf("%s%d", ff.prefix, i)
			body.Items = append(body.Items, esiFittingItem{Flag: flag, Quantity: 1, TypeID: p.id})
			if p.ownCharge > 0 {
				// A module with its own charge carries it in its slot.
				body.Items = append(body.Items, esiFittingItem{Flag: flag, Quantity: 1, TypeID: p.ownCharge})
				continue
			}
			if _, ok := weaponFlag[p.id]; !ok {
				weaponFlag[p.id] = flag
			}
		}
	}
	for _, it := range doc.Items {
		switch it.FamilyIn(familyOf) {
		case fitview.FitFamilyDrone:
			body.Items = append(body.Items, esiFittingItem{Flag: "DroneBay", Quantity: int64(it.Qty), TypeID: it.TypeID})
		case fitview.FitFamilyFighter:
			body.Items = append(body.Items, esiFittingItem{Flag: "FighterBay", Quantity: int64(it.Qty), TypeID: it.TypeID})
		case fitview.FitFamilyCargo:
			body.Items = append(body.Items, esiFittingItem{Flag: "Cargo", Quantity: int64(it.Qty), TypeID: it.TypeID})
		}
	}
	for weapon, charge := range doc.Charges {
		flag, ok := weaponFlag[weapon]
		if !ok {
			continue // weapon not fitted: its charge can't ride along
		}
		body.Items = append(body.Items, esiFittingItem{Flag: flag, Quantity: 1, TypeID: charge})
	}
	return body, nil
}

// esiSaveToEVEHint turns an ESI failure into a plain sentence for
// the editor; token values never appear.
func esiSaveToEVEHint(err error) string {
	if se, ok := errors.AsType[*esi.StatusError](err); ok {
		switch se.Code {
		case http.StatusBadRequest:
			return "EVE rejected the fitting as sent, or the character's fitting list is full"
		case http.StatusForbidden:
			return "this character hasn't granted fitting write access"
		case http.StatusUnprocessableEntity:
			return "EVE couldn't place one of the modules"
		}
		return fmt.Sprintf("EVE answered status %d", se.Code)
	}
	if errors.Is(err, esi.ErrErrorLimit) {
		return "EVE is rate-limiting requests right now"
	}
	return "the request to EVE failed"
}

// fitSaveToEVERequest is POST /fittings/save-to-eve/: the target
// character plus the fit document.
type fitSaveToEVERequest struct {
	fitview.FitDoc
	CharacterID int64 `json:"characterId"`
}

// handleFitSaveToEVE serves POST /fittings/save-to-eve/: map the
// editor document to ESI slot flags and create the fitting in-game
// for one of the signed-in user's characters. A 403 (character
// linked before the write scope existed) is reported as "sign in
// again", never silently swallowed.
func (app *tool) handleFitSaveToEVE(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	userID := app.deps.UserID(ctx)
	var req fitSaveToEVERequest
	body := http.MaxBytesReader(w, r.Body, 256<<10)
	if err := json.NewDecoder(body).Decode(&req); err != nil {
		writeFitJSON(w, map[string]any{"ok": false, "error": "That fitting couldn't be read."})
		return
	}
	fitview.SanitizeFitDoc(&req.FitDoc)
	fail := func(msg string, relink bool) {
		writeFitJSON(w, map[string]any{"ok": false, "error": msg, "relink": relink})
	}

	charName, owned := app.fitPilotLabel(ctx, userID, req.CharacterID)
	if !owned {
		fail("That character isn't one of yours.", false)
		return
	}
	if req.ShipTypeID <= 0 {
		fail("Pick a ship before saving to EVE.", false)
		return
	}
	name := strings.TrimSpace(req.Name)
	if name == "" {
		name = "Unnamed fit"
	}

	snap, err := fit.LoadSnapshot(ctx, app.queries, fitview.FitDocTypeIDs(&req.FitDoc))
	if err != nil {
		logging.Errorf("fittings save-to-eve: snapshot: %v", err)
		fail("Could not read the module data; try again.", false)
		return
	}
	familyOf := map[int64]string{}
	for _, it := range req.Items {
		familyOf[it.TypeID] = fitview.FitSlotFamilyOf(snap, it.TypeID)
	}
	esiBody, err := fitESIFittingBody(name, &req.FitDoc, familyOf)
	if err != nil {
		fail(err.Error(), false)
		return
	}

	ch, err := app.queries.GetCharacter(ctx, req.CharacterID)
	if err != nil {
		fail("That character isn't one of yours.", false)
		return
	}
	token, err := app.deps.AccessToken(ctx, ch)
	if err != nil {
		logging.Errorf("fittings save-to-eve: token for character %d: %v", req.CharacterID, err)
		fail("Could not reach EVE for "+charName+". Sign in again if it keeps failing.", true)
		return
	}
	var created struct {
		FittingID int64 `json:"fitting_id"`
	}
	path := fmt.Sprintf("/characters/%d/fittings/", req.CharacterID)
	if err := app.deps.PostESI(ctx, token, path, esiBody, &created); err != nil {
		var se *esi.StatusError
		if errors.As(err, &se) && se.Code == http.StatusForbidden {
			fail(charName+" was linked before EveSynapse asked for fitting write access. Sign in again to grant it, then save once more.", true)
			return
		}
		logging.Errorf("fittings save-to-eve: ESI POST %s: %v", path, err)
		fail("EVE refused the fitting ("+esiSaveToEVEHint(err)+").", false)
		return
	}

	// Refresh the cached fittings so the new fit shows up in the
	// list without waiting for the next worker cycle.
	if ferr := app.deps.RefreshSnapshot(ctx, ch, esi.SnapFittings); ferr != nil {
		logging.Errorf("fittings save-to-eve: refetch fittings for character %d: %v", req.CharacterID, ferr)
	}
	writeFitJSON(w, map[string]any{
		"ok": true, "fittingId": created.FittingID, "name": name, "characterId": req.CharacterID,
	})
}

// safeFitNext reports whether n is an on-site path under /fittings/
// safe to hand to http.Redirect (no backslashes or control bytes).
func safeFitNext(n string) bool {
	if !strings.HasPrefix(n, "/fittings/") {
		return false
	}
	for i := 0; i < len(n); i++ {
		if c := n[i]; c == '\\' || c < 0x20 || c == 0x7f {
			return false
		}
	}
	return true
}

// handleFitDelete serves POST /fittings/delete/ (form field id,
// optional on-site next under /fittings/).
func (app *tool) handleFitDelete(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	userID := app.deps.UserID(ctx)
	if userID == 0 {
		http.Redirect(w, r, "/fittings/", http.StatusSeeOther)
		return
	}
	dest := "/fittings/"
	if err := r.ParseForm(); err == nil {
		if id, perr := strconv.ParseInt(r.FormValue("id"), 10, 64); perr == nil && id > 0 {
			if err := app.queries.DeleteLocalFitting(ctx, db.DeleteLocalFittingParams{ID: id, UserID: userID}); err != nil {
				logging.Errorf("fittings delete: %d: %v", id, err)
			}
		}
		if next := r.FormValue("next"); safeFitNext(next) {
			dest = next
		}
	}
	http.Redirect(w, r, dest, http.StatusSeeOther)
}

// fitMineRow is one entry in the your-fits search results.
type fitMineRow struct {
	ID       int64  `json:"id"`
	Name     string `json:"name"`
	ShipName string `json:"shipName"`
	// ShipTypeID draws the ship's icon beside the fit in the search.
	ShipTypeID int64  `json:"shipTypeId"`
	Mine       bool   `json:"mine"`
	IsPublic   bool   `json:"isPublic"`
	IsDraft    bool   `json:"isDraft"`
	IsESI      bool   `json:"isESI,omitempty"`
	Author     string `json:"author,omitempty"`
}

// handleFitMineJSON serves GET /fittings/mine.json: the user's
// saved fits matching q, plus other users' public fits when
// community=1 (bounded, capped at 20). Drives the your-fits
// search bar on the fitting screen.
func (app *tool) handleFitMineJSON(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	userID := app.deps.UserID(ctx)
	if userID == 0 {
		http.Error(w, "Sign in first.", http.StatusForbidden)
		return
	}
	q := strings.TrimSpace(r.URL.Query().Get("q"))
	// No query is the editor's Open fit list: the most recently
	// changed saved fits, nothing else.
	recent := q == ""
	if len(q) < 2 && !recent {
		writeFitJSON(w, []fitMineRow{})
		return
	}
	rows, err := app.queries.SearchLocalFittings(ctx, db.SearchLocalFittingsParams{UserID: userID, Q: q})
	if err != nil {
		logging.Errorf("fittings mine search: %v", err)
		http.Error(w, "That search couldn't run.", http.StatusInternalServerError)
		return
	}
	out := make([]fitMineRow, 0, len(rows)+20)
	for _, row := range rows {
		out = append(out, fitMineRow{
			ID: row.ID, Name: row.Name, ShipName: row.ShipName, ShipTypeID: row.ShipTypeID,
			Mine: true, IsPublic: row.IsPublic, IsDraft: row.IsDraft,
		})
	}
	if recent {
		writeFitJSON(w, out)
		return
	}
	// ESI fittings for the active character
	// These are the in-game fittings from the character's ESI snapshot.
	if charID := app.deps.SessionCharacterID(ctx); charID != 0 {
		if char, err := app.queries.GetCharacter(ctx, charID); err == nil && char.UserID == userID {
			var fittings esi.Fittings
			if err := app.deps.StoredSnapshot(ctx, char, esi.SnapFittings, &fittings); err == nil {
				qLower := strings.ToLower(q)
				for _, f := range fittings {
					shipName := app.deps.TypeNameOrID(ctx, f.ShipTypeID)
					if strings.Contains(strings.ToLower(f.Name), qLower) || strings.Contains(strings.ToLower(shipName), qLower) {
						out = append(out, fitMineRow{
							ID:   -f.FittingID, // negative ID marks ESI fit
							Name: f.Name, ShipName: shipName, ShipTypeID: f.ShipTypeID,
							Mine: true, IsESI: true,
						})
					}
				}
			}
		}
	}
	if r.URL.Query().Get("community") == "1" {
		pub, err := app.queries.SearchPublicFittings(ctx, db.SearchPublicFittingsParams{UserID: userID, Q: q})
		if err != nil {
			logging.Errorf("fittings community search: %v", err)
		} else {
			for _, row := range pub {
				author := row.AuthorName
				out = append(out, fitMineRow{
					ID: row.ID, Name: row.Name, ShipName: row.ShipName, ShipTypeID: row.ShipTypeID,
					Mine: false, IsPublic: true, Author: author,
				})
			}
		}
	}
	if len(out) > 20 {
		out = out[:20]
	}
	writeFitJSON(w, out)
}

// handleFitFork serves POST /fittings/fork/: copy another user's
// public fit into the caller's own fittings as a draft. The
// origin is noted in the description; the source fit is never
// touched.
func (app *tool) handleFitFork(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	userID := app.deps.UserID(ctx)
	if userID == 0 {
		http.Error(w, "Sign in first.", http.StatusForbidden)
		return
	}
	var req struct {
		ID int64 `json:"id"`
	}
	body := http.MaxBytesReader(w, r.Body, 64<<10)
	if err := json.NewDecoder(body).Decode(&req); err != nil || req.ID <= 0 {
		http.Error(w, "That fit couldn't be read.", http.StatusBadRequest)
		return
	}
	src, err := app.queries.GetPublicFitting(ctx, req.ID)
	if err != nil {
		http.Error(w, "That fit couldn't be found.", http.StatusNotFound)
		return
	}
	if src.UserID == userID {
		writeFitJSON(w, map[string]any{"id": src.ID})
		return
	}
	var doc fitview.FitDoc
	if err := json.Unmarshal([]byte(src.ItemsJson), &doc); err != nil {
		http.Error(w, "That fit couldn't be read.", http.StatusBadRequest)
		return
	}
	fitview.SanitizeFitDoc(&doc)
	author := src.AuthorName
	origin := fmt.Sprintf("Based on %q by %s.", src.Name, author)
	if doc.Description != "" {
		doc.Description += "\n\n" + origin
	} else {
		doc.Description = origin
	}
	// Forks are always private drafts; the user publishes
	// deliberately via the Make public toggle.
	doc.Tags = nil
	doc.Name = src.Name
	raw, err := json.Marshal(doc)
	if err != nil {
		http.Error(w, "That fit couldn't be copied.", http.StatusInternalServerError)
		return
	}
	now := time.Now().UTC()
	row, err := app.queries.CreateLocalFitting(ctx, db.CreateLocalFittingParams{
		UserID: userID, Name: doc.Name, ShipTypeID: doc.ShipTypeID,
		ItemsJson: string(raw), IsPublic: false, IsDraft: true,
		CreatedAt: now, UpdatedAt: now,
	})
	if err != nil {
		logging.Errorf("fittings fork %d: %v", req.ID, err)
		http.Error(w, "That fit couldn't be copied.", http.StatusInternalServerError)
		return
	}
	writeFitJSON(w, map[string]any{"id": row.ID})
}

// sessionFitStash carries an imported fit (plus its notes)
// across the import redirect into the page render.
const sessionFitStash = "fit_stash"

// handleFitImport serves POST /fittings/import/ (form field
// eft): parse the pasted EFT text, stash the fit, and land back
// on the editor.
func (app *tool) handleFitImport(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	// ParseEFT reads at most 64 KiB; the form around it gets a
	// little more, and nothing past that is read.
	r.Body = http.MaxBytesReader(w, r.Body, 128<<10)
	if err := r.ParseForm(); err != nil {
		http.Redirect(w, r, "/fittings/", http.StatusSeeOther)
		return
	}
	doc, notes := app.deps.FitBuilder().ParseEFT(ctx, r.FormValue("eft"))
	stash, _ := json.Marshal(struct {
		Doc   *fitview.FitDoc `json:"doc"`
		Notes []string        `json:"notes"`
	}{Doc: doc, Notes: notes})
	app.deps.Sessions().Put(ctx, sessionFitStash, string(stash))
	http.Redirect(w, r, "/fittings/", http.StatusSeeOther)
}

// handleFitExport serves POST /fittings/export/: the posted fit
// as EFT text.
func (app *tool) handleFitExport(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	req, ok := readFitRequest(w, r)
	if !ok {
		return
	}
	w.Header().Set("Content-Type", "text/plain; charset=utf-8")
	_, _ = w.Write([]byte(app.deps.FitBuilder().FormatEFT(ctx, &req.FitDoc)))
}

// attachFitEditor fills PageData.FitEditor: the editor chrome,
// the workbench's first paint, and the user's saved-fit list.
// esiFits is the active character's saved EVE fittings (possibly
// nil), used by the per-fit "View stats" deep link.
func (app *tool) attachFitEditor(ctx context.Context, r *http.Request, data *PageData, characters []db.Character, active db.Character, esiFits esi.Fittings) {
	userID := app.deps.UserID(ctx)
	editor := &fitEditorView{}
	doc := &fitview.FitDoc{Charges: map[int64]int64{}}

	q := r.URL.Query()
	localID, _ := strconv.ParseInt(q.Get("local"), 10, 64)
	esiID, _ := strconv.ParseInt(q.Get("esi"), 10, 64)
	publicID, _ := strconv.ParseInt(q.Get("public"), 10, 64)
	doctrineFitID, _ := strconv.ParseInt(q.Get("doctrine"), 10, 64)
	shipID, _ := strconv.ParseInt(q.Get("ship"), 10, 64)
	killID, _ := strconv.ParseInt(q.Get("kill"), 10, 64)
	switch {
	case localID > 0 && userID > 0:
		if row, err := app.queries.GetLocalFitting(ctx, db.GetLocalFittingParams{ID: localID, UserID: userID}); err == nil {
			var stored fitview.FitDoc
			if json.Unmarshal([]byte(row.ItemsJson), &stored) == nil {
				doc = &stored
				editor.LocalID = row.ID
				editor.IsPublic = row.IsPublic
				editor.ShareToken = row.ShareToken
			}
		}
	case esiID > 0:
		for _, f := range esiFits {
			if f.FittingID == esiID {
				doc = app.deps.FitBuilder().FitDocFromESI(ctx, f)
				break
			}
		}
	case publicID > 0:
		// A public fit. The owner's own opens as their saved fit,
		// so saving edits it in place (and rebuilds its public
		// page); anybody else's opens unsaved: saving makes a copy.
		if row, err := app.queries.GetPublicFitting(ctx, publicID); err == nil {
			var stored fitview.FitDoc
			if json.Unmarshal([]byte(row.ItemsJson), &stored) == nil {
				doc = &stored
				if userID > 0 && row.UserID == userID {
					editor.LocalID = row.ID
					editor.IsPublic = true
				}
			}
		}
	case doctrineFitID > 0:
		// A fit of a doctrine this session can read, likewise.
		if stored, ok := app.deps.DoctrineFitDoc(ctx, userID, doctrineFitID); ok {
			doc = stored
		}
	case killID > 0:
		// A lost fitting, from its kill page: the same EFT text the
		// page's Copy fit gives, read as an import would read it.
		// It opens unsaved; saving makes the visitor's own copy.
		if eft, ok := app.deps.KillFitEFT(ctx, killID); ok {
			if parsed, notes := app.deps.FitBuilder().ParseEFT(ctx, eft); parsed != nil {
				doc, editor.Notes = parsed, notes
			}
		}
	case shipID > 0:
		// An empty fit of one hull, from its item page.
		if cats, err := app.queries.ListSDETypeCategories(ctx, []int64{shipID}); err == nil && len(cats) == 1 && cats[0].CategoryID == itemsheet.CategoryShip {
			doc.ShipTypeID = shipID
		}
	default:
		if raw := app.deps.Sessions().GetString(ctx, sessionFitStash); raw != "" {
			app.deps.Sessions().Remove(ctx, sessionFitStash)
			var stash struct {
				Doc   *fitview.FitDoc `json:"doc"`
				Notes []string        `json:"notes"`
			}
			if json.Unmarshal([]byte(raw), &stash) == nil && stash.Doc != nil {
				doc = stash.Doc
				editor.Notes = stash.Notes
			}
		}
	}
	fitview.SanitizeFitDoc(doc)

	pilotID := int64(0)
	pilotLabel := "All V"
	if active.CharacterID != 0 {
		pilotID = active.CharacterID
		pilotLabel = active.Name
	}
	if want, _ := strconv.ParseInt(q.Get("pilot"), 10, 64); want != 0 {
		for _, ch := range characters {
			if ch.CharacterID == want {
				pilotID, pilotLabel = ch.CharacterID, ch.Name
			}
		}
	}
	editor.PilotID = pilotID
	editor.EVECharID = active.CharacterID
	editor.EVECharName = active.Name
	for _, ch := range characters {
		editor.Pilots = append(editor.Pilots, module.CharLink{
			ID: ch.CharacterID, Name: ch.Name, Active: ch.CharacterID == pilotID,
		})
	}
	cloneID, _ := strconv.ParseInt(q.Get("clone"), 10, 64)
	editor.Sim = app.deps.FitBuilder().BuildFitSimView(ctx, doc, pilotID, pilotLabel, cloneID)
	if !app.deps.FitHologram(ctx) {
		editor.Sim = editor.Sim.WithStaticHologram()
	}
	// Share points at the fit's own page: its public one, or its
	// link-only one; with neither it offers the two (fitting.html).
	sharePath := ""
	switch {
	case editor.LocalID > 0 && editor.IsPublic:
		sharePath = module.PublicFitsPath + "fit/" + strconv.FormatInt(editor.LocalID, 10) + "/"
	case editor.LocalID > 0 && editor.ShareToken != "":
		sharePath = "/fittings/share/" + editor.ShareToken + "/"
	}
	if editor.Sim != nil {
		editor.ShareCard = module.FitShareCard(sharePath, editor.Sim.FitName, editor.Sim.ShipName)
	}
	editor.CloneID = editor.Sim.CloneID
	editor.Clones = editor.Sim.Clones

	editor.Description = doc.Description
	editor.TagsList = doc.Tags
	editor.Tags = strings.Join(doc.Tags, ", ")
	editor.TagList = doc.Tags
	// The editor does not embed the your-fits list (the search bar
	// above loads fits through /fittings/mine.json), so the whole fits
	// table is not pulled for this page.
	data.FitEditor = editor
}

// rfc3339 is a timestamp as the front end reads it.
func rfc3339(t time.Time) string { return t.UTC().Format(time.RFC3339) }
