package app

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"math"
	"net/http"
	"net/url"
	"strconv"
	"strings"

	"evesynapse/internal/app/industryfac"
	db "evesynapse/internal/db/sqlc"
	"evesynapse/internal/industryrules"
	"evesynapse/internal/logging"
	"evesynapse/internal/reactionplan"
)

const (
	industryStructuresPath = "/industry/structures/"
	maxSavedStructures     = 50
)

var industryHullChoices = []struct {
	id    int64
	label string
}{
	{industryfac.SotiyoTypeID, "Sotiyo (engineering complex, -1% mat, -30% time)"},
	{industryfac.AzbelTypeID, "Azbel (engineering complex, -1% mat, -20% time)"},
	{industryfac.RaitaruTypeID, "Raitaru (engineering complex, -1% mat, -15% time)"},
	{reactionplan.TataraTypeID, "Tatara (refinery, -25% reaction time)"},
	{reactionplan.AthanorTypeID, "Athanor (refinery)"},
}

// industryStructuresView backs /industry/structures/.
type industryStructuresView struct {
	SignedIn     bool
	ComplexRows  []industryStructRow
	RefineryRows []industryStructRow
	HasRows      bool
	Form         industryStructForm
	Hulls        []industryStructChoice
	MERigs       []industryStructChoice
	TERigs       []industryStructChoice
	Full         bool
}

type industryStructChoice struct {
	Key   string
	Label string
	On    bool
}

type industryStructRow struct {
	ID       int64
	Name     string
	Badge    string
	BadgeKey string
	System   string
	Band     string
	BandKey  string
	Hull     string
	Rigs     string
	SCI      string
	Tax      string
	Mat      string
	Time     string
	EditHref string
	Saved    bool
	Warn     string
}

type industryStructForm struct {
	ID           int64
	StructureID  int64
	Name         string
	System       string
	Tax          string
	SCI          string
	CourierISK   string
	CourierM3    string
	CourierPct   string
	Default      bool
	Title        string
	RigFitMode   string
	RigSlots     [3]industryRigSlot
	RigLoadError bool
	HullID       int64
	ServiceMode  string
	ServiceError bool
	Services     []industryServiceChoice
}

type industryServiceChoice struct {
	ID       int64
	Name     string
	Selected bool
	Disabled bool
	Warning  string
}

type industryRigSlot struct {
	ID   string
	Name string
}

func (app *Application) handleIndustryStructures(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	data := &pageData{
		ShellData:          app.PageShell(ctx),
		IndustryStructures: app.buildIndustryStructuresView(ctx, app.userID(ctx), r.URL.Query()),
	}
	app.render(ctx, w, http.StatusOK, "industry_structures.html", data)
}

func (app *Application) buildIndustryStructuresView(ctx context.Context, userID int64, q url.Values) *industryStructuresView {
	v := &industryStructuresView{
		SignedIn: userID != 0,
		Form:     industryStructForm{Title: "Add a structure", Tax: "0", CourierISK: "0", CourierM3: "1", CourierPct: "0"},
	}
	formHull, formME, formTE := industryfac.RaitaruTypeID, reactionplan.RigT2, reactionplan.RigT2
	editID, _ := strconv.ParseInt(q.Get("edit"), 10, 64)
	fromCorp, _ := strconv.ParseInt(q.Get("corp"), 10, 64)
	fromStructID, _ := strconv.ParseInt(q.Get("structure_id"), 10, 64)

	savedCount := 0
	savedByStruct := map[int64]bool{}
	if userID != 0 {
		rows, err := app.queries.ListUserIndustryFacilities(ctx, userID)
		if err != nil {
			logging.Errorf("industry structures: list for user %d: %v", userID, err)
		}
		savedCount = len(rows)
		for _, r := range rows {
			if r.StructureID.Valid && r.StructureID.Int64 > 0 {
				savedByStruct[r.StructureID.Int64] = true
			}
			activity := r.Activity
			if activity == "" {
				if industryfac.IsRefinery(r.HullTypeID) {
					activity = "reaction"
				} else {
					activity = "manufacturing"
				}
			}
			f := reactionplan.Facility{
				Hull:  r.HullTypeID,
				MERig: reactionplan.ParseRig(r.MeRig),
				TERig: reactionplan.ParseRig(r.TeRig),
				Tax:   r.FacilityTaxPct / 100,
			}
			io := industryfac.SystemForActivity(ctx, app, r.SystemID, activity, f, r.SciOverridePct)
			row := formatIndustryStructRow(io, r.Name, true)
			row.ID = r.ID
			row.Badge, row.BadgeKey = "Saved", "saved"
			if r.IsDefault {
				row.Badge, row.BadgeKey = "Default", "default"
			}
			row.EditHref = industryStructuresPath + "?edit=" + strconv.FormatInt(r.ID, 10) + "#st-form"
			if activity == "reaction" {
				v.RefineryRows = append(v.RefineryRows, row)
			} else {
				v.ComplexRows = append(v.ComplexRows, row)
			}
			if r.ID == editID {
				formHull = r.HullTypeID
				formME = reactionplan.ParseRig(r.MeRig)
				formTE = reactionplan.ParseRig(r.TeRig)
				v.Form = industryStructForm{
					ID:          r.ID,
					Name:        r.Name,
					System:      io.System,
					Tax:         trimStructFloat(r.FacilityTaxPct),
					CourierISK:  trimStructFloat(r.CourierIsk),
					CourierM3:   trimStructFloat(r.CourierM3),
					CourierPct:  trimStructFloat(r.CourierJitaSellPct),
					Default:     r.IsDefault,
					Title:       "Edit " + r.Name,
					RigFitMode:  r.RigFitMode,
					ServiceMode: r.ServiceFitMode,
					HullID:      r.HullTypeID,
				}
				v.Form.Services, v.Form.ServiceError = app.industryServiceChoices(ctx, userID, r.ID, r.HullTypeID)
				if r.RigFitMode == "exact" {
					rigRows, rigErr := app.pool.Query(ctx, `SELECT r.slot,r.rig_type_id,COALESCE(t.name,'')
						FROM industry_facility_rigs r LEFT JOIN sde_types t ON t.type_id=r.rig_type_id
						WHERE r.facility_id=$1 ORDER BY r.slot`, r.ID)
					if rigErr != nil {
						v.Form.RigLoadError = true
						logging.Errorf("industry structures: read exact rigs: %v", rigErr)
					} else {
						for rigRows.Next() {
							var slot int
							var rigID int64
							var name string
							if err := rigRows.Scan(&slot, &rigID, &name); err != nil {
								v.Form.RigLoadError = true
								logging.Errorf("industry structures: read exact rig: %v", err)
								break
							}
							if slot >= 0 && slot < len(v.Form.RigSlots) {
								if name == "" {
									name = fmt.Sprintf("Unavailable rig #%d", rigID)
								}
								v.Form.RigSlots[slot] = industryRigSlot{ID: strconv.FormatInt(rigID, 10), Name: name}
							}
						}
						if err := rigRows.Err(); err != nil {
							v.Form.RigLoadError = true
							logging.Errorf("industry structures: read exact rigs: %v", err)
						}
						rigRows.Close()
					}
				}
				if r.StructureID.Valid {
					v.Form.StructureID = r.StructureID.Int64
				}
				if r.SciOverridePct.Valid {
					v.Form.SCI = trimStructFloat(r.SciOverridePct.Float64)
				}
			}
		}

		var charIDs []int64
		if chars, err := app.queries.ListCharactersByUser(ctx, userID); err == nil {
			for _, c := range chars {
				charIDs = append(charIDs, c.CharacterID)
			}
		}
		if len(charIDs) > 0 {
			for _, co := range industryfac.CorpComplexes(ctx, app, charIDs) {
				if !savedByStruct[co.StructureID] {
					row := formatIndustryStructRow(co, co.Name, false)
					row.Badge, row.BadgeKey = "Corp", "corp"
					if !co.RigsKnown {
						row.Rigs = "Rigs not on file"
					}
					row.EditHref = industryStructuresPath + "?corp=" + strconv.FormatInt(co.StructureID, 10) + "#st-form"
					v.ComplexRows = append(v.ComplexRows, row)
				}
				if co.StructureID == fromCorp && editID == 0 {
					formHull = co.Fac.Hull
					if co.RigsKnown {
						formME, formTE = co.Fac.MERig, co.Fac.TERig
					}
					v.Form = industryStructForm{
						StructureID: co.StructureID,
						Name:        co.Name,
						System:      co.System,
						Tax:         "0",
						CourierISK:  "0",
						CourierM3:   "1",
						CourierPct:  "0",
						Title:       "Save " + co.Name + " with its rigs and tax",
					}
				}
			}
			for _, ro := range industryfac.CorpRefineries(ctx, app, charIDs) {
				if !savedByStruct[ro.StructureID] {
					row := formatIndustryStructRow(ro, ro.Name, false)
					row.Badge, row.BadgeKey = "Corp", "corp"
					if !ro.RigsKnown {
						row.Rigs = "Rigs not on file"
					}
					row.EditHref = industryStructuresPath + "?corp=" + strconv.FormatInt(ro.StructureID, 10) + "#st-form"
					v.RefineryRows = append(v.RefineryRows, row)
				}
				if ro.StructureID == fromCorp && editID == 0 {
					formHull = ro.Fac.Hull
					if ro.RigsKnown {
						formME, formTE = ro.Fac.MERig, ro.Fac.TERig
					}
					v.Form = industryStructForm{
						StructureID: ro.StructureID,
						Name:        ro.Name,
						System:      ro.System,
						Tax:         "0",
						CourierISK:  "0",
						CourierM3:   "1",
						CourierPct:  "0",
						Title:       "Save " + ro.Name + " with its rigs and tax",
					}
				}
			}
		}

		// Prefill when linked from Profit Analysis (?structure_id=...).
		if fromStructID > 0 && editID == 0 && fromCorp == 0 {
			v.Form.StructureID = fromStructID
			if rawName := strings.TrimSpace(q.Get("name")); rawName != "" {
				v.Form.Name = rawName
			} else if title := app.econLocationTitle(ctx, fromStructID); title != "" && !strings.HasPrefix(title, "Structure #") {
				v.Form.Name = title
			}
			if sc, err := app.queries.GetStructureContext(ctx, fromStructID); err == nil {
				if sc.SystemID > 0 {
					if sys, serr := app.queries.GetSDESystem(ctx, sc.SystemID); serr == nil && sys.Name != "" {
						v.Form.System = sys.Name
					}
				}
				if industryfac.IsComplex(sc.TypeID) || industryfac.IsRefinery(sc.TypeID) {
					formHull = sc.TypeID
				}
			}
			if rawSys := strings.TrimSpace(q.Get("system")); rawSys != "" {
				v.Form.System = rawSys
			}
			if v.Form.Name != "" {
				v.Form.Title = "Save " + v.Form.Name
			} else {
				v.Form.Title = "Save structure #" + strconv.FormatInt(fromStructID, 10)
			}
		}
	}

	v.HasRows = len(v.ComplexRows) > 0 || len(v.RefineryRows) > 0
	v.Full = savedCount >= maxSavedStructures && v.Form.ID == 0
	for _, h := range industryHullChoices {
		v.Hulls = append(v.Hulls, industryStructChoice{Key: strconv.FormatInt(h.id, 10), Label: h.label, On: h.id == formHull})
	}
	rigs := []struct {
		r  reactionplan.RigTier
		me string
		te string
	}{
		{reactionplan.RigNone, "No ME rig", "No TE rig"},
		{reactionplan.RigT1, "T1 ME rig (2% base)", "T1 TE rig (20% base)"},
		{reactionplan.RigT2, "T2 ME rig (2.4% base)", "T2 TE rig (24% base)"},
	}
	for _, r := range rigs {
		v.MERigs = append(v.MERigs, industryStructChoice{Key: string(r.r), Label: r.me, On: r.r == formME})
		v.TERigs = append(v.TERigs, industryStructChoice{Key: string(r.r), Label: r.te, On: r.r == formTE})
	}
	return v
}

func formatIndustryStructRow(o industryfac.Option, name string, saved bool) industryStructRow {
	f := o.Fac
	row := industryStructRow{
		Name:    name,
		System:  o.System,
		Band:    f.Band.Label(),
		BandKey: string(f.Band),
		Hull:    industryfac.HullName(f.Hull),
		Rigs:    "ME " + structRigLabel(f.MERig) + " / TE " + structRigLabel(f.TERig),
		Tax:     fmtStructPct(f.Tax*100, 2),
		SCI:     "-",
		Mat:     "-",
		Time:    "-",
		Saved:   saved,
		Warn:    o.Warn,
	}
	if o.SCIKnown {
		row.SCI = fmtStructPct(f.SCI*100, 2)
	}
	if industryfac.IsRefinery(f.Hull) {
		row.Mat = fmtStructPct(-(1-f.MaterialFactor())*100, 2)
		row.Time = fmtStructPct(-(1-f.TimeFactor(0))*100, 1)
	} else if industryfac.IsComplex(f.Hull) {
		mat, tm, _ := industryfac.ManufacturingFactors(f.Hull, f.MERig, f.TERig, f.Band)
		row.Mat = fmtStructPct(-(1-mat)*100, 2)
		row.Time = fmtStructPct(-(1-tm)*100, 1)
	}
	return row
}

func structRigLabel(r reactionplan.RigTier) string {
	switch r {
	case reactionplan.RigT1:
		return "T1"
	case reactionplan.RigT2:
		return "T2"
	default:
		return "none"
	}
}

func fmtStructPct(v float64, dp int) string {
	return fmt.Sprintf("%.*f%%", dp, v)
}

func trimStructFloat(v float64) string {
	return strconv.FormatFloat(v, 'f', -1, 64)
}

func (app *Application) industryServiceChoices(ctx context.Context, userID, facilityID, hullID int64) ([]industryServiceChoice, bool) {
	tx, err := app.pool.Begin(ctx)
	if err != nil {
		return nil, true
	}
	defer tx.Rollback(ctx) //nolint:errcheck
	var systemID int64
	var security float64
	if err := tx.QueryRow(ctx, `SELECT f.system_id,s.security FROM user_industry_facilities f
		JOIN sde_systems s ON s.system_id=f.system_id WHERE f.id=$1 AND f.user_id=$2`, facilityID, userID).
		Scan(&systemID, &security); err != nil {
		return nil, true
	}
	band := string(reactionplan.BandOf(security, reactionplan.IsWormholeSystem(systemID)))
	rows, err := tx.Query(ctx, `SELECT s.service_type_id,COALESCE(t.name,'') FROM industry_facility_services s
		JOIN user_industry_facilities f ON f.id=s.facility_id AND f.user_id=$1
		LEFT JOIN sde_types t ON t.type_id=s.service_type_id WHERE f.id=$2 ORDER BY s.slot`, userID, facilityID)
	if err != nil {
		return nil, true
	}
	saved := map[int64]string{}
	var savedOrder []int64
	for rows.Next() {
		var id int64
		var name string
		if err = rows.Scan(&id, &name); err != nil {
			break
		}
		saved[id] = name
		savedOrder = append(savedOrder, id)
	}
	if err == nil {
		err = rows.Err()
	}
	rows.Close()
	if err != nil {
		return nil, true
	}
	options, err := industryfac.ListServiceOptions(ctx, tx, hullID)
	if err != nil {
		return nil, true
	}
	ids := make([]int64, 0, len(options))
	for _, option := range options {
		ids = append(ids, option.TypeID)
	}
	hull, facts, err := industryfac.ServiceFitFacts(ctx, tx, hullID, ids, band)
	if err != nil {
		logging.Errorf("industry structures: service choices: %v", err)
		return nil, true
	}
	var out []industryServiceChoice
	for i, option := range options {
		_, selected := saved[option.TypeID]
		choice := industryServiceChoice{ID: option.TypeID, Name: option.Name, Selected: selected}
		if err := industryrules.ValidateServiceFit(hull, []industryrules.ServiceFitItem{facts[i]}); err != nil {
			choice.Warning = "Security or fitting compatibility is unavailable."
			choice.Disabled = !selected
		}
		out = append(out, choice)
		delete(saved, option.TypeID)
	}
	for _, id := range savedOrder {
		name, exists := saved[id]
		if !exists {
			continue
		}
		if name == "" {
			name = fmt.Sprintf("Unavailable service #%d", id)
		}
		out = append(out, industryServiceChoice{ID: id, Name: name, Selected: true,
			Warning: "Saved service is unavailable for this hull; remove it to save changes."})
		delete(saved, id)
	}
	return out, false
}

func (app *Application) handleIndustryStructureServicesSave(w http.ResponseWriter, r *http.Request) {
	ctx, userID := r.Context(), app.userID(r.Context())
	back := app.flashBack(w, r, industryStructuresPath)
	if userID <= 0 || r.ParseForm() != nil {
		back("That form didn't come through. Try again.")
		return
	}
	id, err := strconv.ParseInt(r.PostForm.Get("id"), 10, 64)
	if err != nil || id <= 0 || len(r.PostForm["service"]) > 8 {
		back("Invalid service fitting.")
		return
	}
	var services []int64
	seen := map[int64]bool{}
	for _, raw := range r.PostForm["service"] {
		serviceID, err := strconv.ParseInt(raw, 10, 64)
		if err != nil || serviceID <= 0 || seen[serviceID] {
			back("Invalid service fitting.")
			return
		}
		seen[serviceID] = true
		services = append(services, serviceID)
	}
	tx, err := app.pool.Begin(ctx)
	if err != nil {
		back("Couldn't save the service assumptions.")
		return
	}
	defer tx.Rollback(ctx) //nolint:errcheck
	if err := industryfac.SaveAssumedServices(ctx, tx, userID, id, services); err != nil {
		logging.Errorf("industry structures: service assumptions: %v", err)
		back("The service assumptions are unavailable or do not fit this hull and system.")
		return
	}
	if err := tx.Commit(ctx); err != nil {
		back("Couldn't save the service assumptions.")
		return
	}
	back("Saved service assumptions; they are not verified online services.")
}

func parseStructureRigSlots(values []string) ([]industryfac.FittedRig, error) {
	if len(values) != 3 {
		return nil, fmt.Errorf("invalid rig slots")
	}
	var rigs []industryfac.FittedRig
	for slot, raw := range values {
		raw = strings.TrimSpace(raw)
		if raw == "" {
			continue
		}
		rigID, err := strconv.ParseInt(raw, 10, 64)
		if err != nil || rigID <= 0 {
			return nil, fmt.Errorf("invalid rig ID")
		}
		rigs = append(rigs, industryfac.FittedRig{Slot: int64(slot), TypeID: rigID})
	}
	return rigs, nil
}

func (app *Application) handleIndustryRigSearch(w http.ResponseWriter, r *http.Request) {
	hull, err := strconv.ParseInt(r.URL.Query().Get("hull"), 10, 64)
	if err != nil {
		http.Error(w, "Invalid hull.", http.StatusBadRequest)
		return
	}
	tx, err := app.pool.Begin(r.Context())
	if err != nil {
		http.Error(w, "Rig search unavailable.", http.StatusInternalServerError)
		return
	}
	defer tx.Rollback(r.Context()) //nolint:errcheck
	rigs, err := industryfac.SearchRigOptions(r.Context(), tx, hull, r.URL.Query().Get("q"))
	if err != nil {
		http.Error(w, "Invalid or unavailable rig search.", http.StatusBadRequest)
		return
	}
	if rigs == nil {
		rigs = []industryfac.RigOption{}
	}
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(rigs)
}

func (app *Application) handleIndustryStructureRigsSave(w http.ResponseWriter, r *http.Request) {
	ctx, userID := r.Context(), app.userID(r.Context())
	back := app.flashBack(w, r, industryStructuresPath)
	if userID <= 0 || r.ParseForm() != nil {
		back("That form didn't come through. Try again.")
		return
	}
	id, err := strconv.ParseInt(r.PostForm.Get("id"), 10, 64)
	if err != nil || id <= 0 {
		back("Invalid rig fitting.")
		return
	}
	rigs, err := parseStructureRigSlots(r.PostForm["rig_slot"])
	if err != nil {
		back("Invalid rig fitting.")
		return
	}
	tx, err := app.pool.Begin(ctx)
	if err != nil {
		back("Couldn't save that fitting.")
		return
	}
	defer tx.Rollback(ctx) //nolint:errcheck
	if err := industryfac.SaveExactRigFit(ctx, tx, userID, id, rigs); err != nil {
		logging.Errorf("industry structures: exact rig save: %v", err)
		back("Fitting unavailable or invalid. Check rig type, size, slots, calibration and group limits.")
		return
	}
	if err := tx.Commit(ctx); err != nil {
		back("Couldn't save that fitting.")
		return
	}
	back("Saved exact rig slots. Existing planners still use the legacy tier estimates.")
}

func (app *Application) handleIndustryStructureSave(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	userID := app.userID(ctx)
	back := app.flashBack(w, r, industryStructuresPath)
	if userID == 0 || r.ParseForm() != nil {
		back("That form didn't come through. Try again.")
		return
	}
	f := r.PostForm
	name := strings.TrimSpace(f.Get("name"))
	if name == "" || len(name) > 80 {
		back("Give the structure a name of up to 80 characters.")
		return
	}
	hull, _ := strconv.ParseInt(f.Get("hull"), 10, 64)
	known := false
	for _, h := range industryHullChoices {
		known = known || h.id == hull
	}
	if !known {
		back("Pick a refinery or engineering complex hull.")
		return
	}
	sysText := strings.TrimSpace(f.Get("system"))
	var sys struct {
		SystemID int64
		Security float64
	}
	var err error
	if n, perr := strconv.ParseInt(sysText, 10, 64); perr == nil {
		var row db.GetSDESystemRow
		row, err = app.queries.GetSDESystem(ctx, n)
		sys.SystemID, sys.Security = row.SystemID, row.Security
	} else {
		var row db.GetSDESystemByNameRow
		row, err = app.queries.GetSDESystemByName(ctx, sysText)
		sys.SystemID, sys.Security = row.SystemID, row.Security
	}
	if err != nil || sysText == "" {
		back("No solar system is named \"" + sysText + "\".")
		return
	}
	band := reactionplan.BandOf(sys.Security, reactionplan.IsWormholeSystem(sys.SystemID))
	if industryfac.IsRefinery(hull) && band == reactionplan.High {
		back("Reactions cannot run in high security space: pick a Lowsec, Nullsec or wormhole system.")
		return
	}
	tax, err := strconv.ParseFloat(strings.TrimSuffix(strings.TrimSpace(f.Get("tax")), "%"), 64)
	if strings.TrimSpace(f.Get("tax")) == "" {
		tax, err = 0, nil
	}
	if err != nil || tax < 0 || tax > 50 || math.IsNaN(tax) {
		back("Facility tax is a percent from 0 to 50.")
		return
	}
	courierValue := func(name string, defaultValue float64, positive bool) (float64, bool) {
		raw := strings.TrimSpace(f.Get(name))
		if raw == "" {
			return defaultValue, true
		}
		value, err := strconv.ParseFloat(raw, 64)
		return value, err == nil && !math.IsNaN(value) && !math.IsInf(value, 0) &&
			value >= 0 && (!positive || value > 0)
	}
	courierISK, okISK := courierValue("courier_isk", 0, false)
	courierM3, okM3 := courierValue("courier_m3", 1, true)
	courierPct, okPct := courierValue("courier_pct", 0, false)
	if !okISK || !okM3 || !okPct {
		back("Courier ISK and percentage must be non-negative, and volume must be greater than zero.")
		return
	}
	var sci sql.NullFloat64
	if raw := strings.TrimSuffix(strings.TrimSpace(f.Get("sci")), "%"); raw != "" {
		v, err := strconv.ParseFloat(raw, 64)
		if err != nil || v < 0 || v > 100 || math.IsNaN(v) {
			back("The cost index is a percent from 0 to 100.")
			return
		}
		sci = sql.NullFloat64{Float64: v, Valid: true}
	}
	var sid sql.NullInt64
	if n, err := strconv.ParseInt(f.Get("structure_id"), 10, 64); err == nil && n > 0 {
		sid = sql.NullInt64{Int64: n, Valid: true}
	}
	activity := "manufacturing"
	if industryfac.IsRefinery(hull) {
		activity = "reaction"
	}
	me, te := string(reactionplan.ParseRig(f.Get("me"))), string(reactionplan.ParseRig(f.Get("te")))
	isDefault := f.Get("default") == "1"
	id, _ := strconv.ParseInt(f.Get("id"), 10, 64)
	var createRigs []industryfac.FittedRig
	if id <= 0 && len(f["rig_slot"]) > 0 {
		createRigs, err = parseStructureRigSlots(f["rig_slot"])
		if err != nil || (len(createRigs) > 0 && f.Get("exact_fit") != "1") {
			back("Check the rig slots and choose to save the exact fitting.")
			return
		}
	}
	if id <= 0 && f.Get("exact_fit") == "1" && len(f["rig_slot"]) != 3 {
		back("Invalid rig fitting.")
		return
	}
	tx, err := app.pool.Begin(ctx)
	if err != nil {
		back("Couldn't save that right now.")
		return
	}
	defer tx.Rollback(ctx) //nolint:errcheck
	q := app.queries.WithTx(tx)
	var oldSID int64
	if id > 0 {
		var mode, serviceMode string
		var previousSID sql.NullInt64
		if err = tx.QueryRow(ctx, `SELECT rig_fit_mode,service_fit_mode,structure_id FROM user_industry_facilities
			WHERE id=$1 AND user_id=$2 FOR UPDATE`, id, userID).Scan(&mode, &serviceMode, &previousSID); err != nil {
			back("That structure is not available.")
			return
		}
		if previousSID.Valid {
			oldSID = previousSID.Int64
		}
		if mode == "exact" {
			rows, err := tx.Query(ctx, `SELECT slot,rig_type_id FROM industry_facility_rigs WHERE facility_id=$1 ORDER BY slot`, id)
			if err != nil {
				back("Couldn't verify the saved rig fitting.")
				return
			}
			var rigs []industryfac.FittedRig
			for rows.Next() {
				var rig industryfac.FittedRig
				if err = rows.Scan(&rig.Slot, &rig.TypeID); err != nil {
					break
				}
				rigs = append(rigs, rig)
			}
			if err == nil {
				err = rows.Err()
			}
			rows.Close()
			if err != nil || industryfac.ValidateExactRigFit(ctx, tx, hull, rigs) != nil {
				back("The saved exact rigs do not fit this hull. Change the rig slots first.")
				return
			}
		}
		if serviceMode == "assumed" {
			rows, err := tx.Query(ctx, `SELECT service_type_id FROM industry_facility_services WHERE facility_id=$1 ORDER BY slot`, id)
			if err != nil {
				back("Couldn't verify the saved service assumptions.")
				return
			}
			var ids []int64
			for rows.Next() {
				var serviceID int64
				if err = rows.Scan(&serviceID); err != nil {
					break
				}
				ids = append(ids, serviceID)
			}
			if err == nil {
				err = rows.Err()
			}
			rows.Close()
			if err != nil {
				back("Couldn't verify the saved service assumptions.")
				return
			}
			hullFacts, services, err := industryfac.ServiceFitFacts(ctx, tx, hull, ids, string(band))
			if err != nil || industryrules.ValidateServiceFit(hullFacts, services) != nil {
				back("The saved service assumptions do not fit this hull or system.")
				return
			}
		}
		err = q.UpdateUserIndustryFacility(ctx, db.UpdateUserIndustryFacilityParams{
			ID: id, UserID: userID, Name: name, StructureID: sid, SystemID: sys.SystemID, HullTypeID: hull, Activity: activity,
			MeRig: me, TeRig: te, FacilityTaxPct: tax, SciOverridePct: sci, IsDefault: isDefault,
			CourierIsk: courierISK, CourierM3: courierM3, CourierJitaSellPct: courierPct,
		})
	} else {
		rows, lerr := q.ListUserIndustryFacilities(ctx, userID)
		if lerr == nil && len(rows) >= maxSavedStructures {
			back("You have " + strconv.Itoa(maxSavedStructures) + " saved structures: delete one first.")
			return
		}
		id, err = q.InsertUserIndustryFacility(ctx, db.InsertUserIndustryFacilityParams{
			UserID: userID, Name: name, StructureID: sid, SystemID: sys.SystemID, HullTypeID: hull, Activity: activity,
			MeRig: me, TeRig: te, FacilityTaxPct: tax, SciOverridePct: sci, IsDefault: isDefault,
			CourierIsk: courierISK, CourierM3: courierM3, CourierJitaSellPct: courierPct,
		})
		if err == nil && f.Get("exact_fit") == "1" {
			if fitErr := industryfac.SaveExactRigFit(ctx, tx, userID, id, createRigs); fitErr != nil {
				back("The exact rig fitting is invalid. Check the hull, rig sizes, slots, calibration and group limits.")
				return
			}
		}
	}
	if err == nil && isDefault {
		err = q.ClearUserIndustryFacilityDefault(ctx, db.ClearUserIndustryFacilityDefaultParams{UserID: userID, Activity: activity, ID: id})
	}
	if err != nil {
		logging.Errorf("industry structures: save for user %d: %v", userID, err)
		back("Couldn't save that right now.")
		return
	}
	if err = tx.Commit(ctx); err != nil {
		logging.Errorf("industry structures: commit save for user %d: %v", userID, err)
		back("Couldn't save that right now.")
		return
	}
	if oldSID > 0 && (!sid.Valid || sid.Int64 != oldSID) {
		app.reapplyFacilityBonusIfUnoverridden(ctx, userID, oldSID)
	}
	if sid.Valid && sid.Int64 > 0 {
		app.reapplyFacilityBonusIfUnoverridden(ctx, userID, sid.Int64)
	}
	back("Saved " + name + ".")
}

func (app *Application) handleIndustryStructureDelete(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	userID := app.userID(ctx)
	back := app.flashBack(w, r, industryStructuresPath)
	id, _ := strconv.ParseInt(r.FormValue("id"), 10, 64)
	if userID == 0 || id <= 0 {
		back("That form didn't come through. Try again.")
		return
	}
	var oldSID int64
	if existing, lerr := app.queries.ListUserIndustryFacilities(ctx, userID); lerr == nil {
		for _, row := range existing {
			if row.ID == id && row.StructureID.Valid {
				oldSID = row.StructureID.Int64
				break
			}
		}
	}
	if err := app.queries.DeleteUserIndustryFacility(ctx, db.DeleteUserIndustryFacilityParams{ID: id, UserID: userID}); err != nil {
		logging.Errorf("industry structures: delete %d for user %d: %v", id, userID, err)
		back("Couldn't delete that right now.")
		return
	}
	if oldSID > 0 {
		app.reapplyFacilityBonusIfUnoverridden(ctx, userID, oldSID)
	}
	back("Deleted.")
}
