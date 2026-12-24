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
	"evesynapse/internal/pipeline"
	"evesynapse/internal/reactionplan"
	"github.com/jackc/pgx/v5"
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
	SignedIn          bool
	ComplexRows       []industryStructRow
	RefineryRows      []industryStructRow
	DetectedLocations []industryStructRow
	HasRows           bool
	Form              industryStructForm
	Hulls             []industryStructChoice
	MERigs            []industryStructChoice
	TERigs            []industryStructChoice
	PIFees            pipeline.PIFees
	Full              bool
}

type industryStructChoice struct {
	Key   string
	Label string
	On    bool
}

type industryStructRow struct {
	ID          int64
	Name        string
	Badge       string
	BadgeKey    string
	System      string
	Band        string
	BandKey     string
	Hull        string
	Rigs        string
	SCI         string
	Tax         string
	Mat         string
	Time        string
	EditHref    string
	MapHref     string
	Saved       bool
	Warn        string
	Mapping     string
	LegacyTier  bool
	StructureID int64
	Source      string
}

type industryStructForm struct {
	Open            bool
	ID              int64
	StructureID     int64
	Name            string
	System          string
	Tax             string
	SCI             string
	CourierISK      string
	CourierM3       string
	CourierPct      string
	Default         bool
	EligibleForAuto bool
	Title           string
	RigFitMode      string
	ExactFit        bool
	RigSlots        [3]industryRigSlot
	RigLoadError    bool
	HullID          int64
	ServiceMode     string
	ServiceError    bool
	Services        []industryServiceChoice
	MappingOptions  []industryStructChoice
}

type industryServiceChoice struct {
	ID       int64
	Name     string
	Selected bool
	Disabled bool
	Warning  string
}

type industryRigSlot struct {
	ID       string
	Name     string
	Families string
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
		PIFees:   pipeline.PIFees{CourierM3: 1},
		Form: industryStructForm{
			Title: "Add a structure", Tax: "0", CourierISK: "0", CourierM3: "1", CourierPct: "0",
			EligibleForAuto: true, RigFitMode: "exact", ExactFit: true,
		},
	}
	if userID != 0 {
		tx, err := app.pool.BeginTx(ctx, pgx.TxOptions{IsoLevel: pgx.RepeatableRead, AccessMode: pgx.ReadOnly})
		if err != nil {
			logging.Errorf("industry structures: begin PI fees read for user %d: %v", userID, err)
		} else {
			fees, ferr := pipeline.LoadPIFees(ctx, tx, userID)
			_ = tx.Rollback(ctx)
			if ferr != nil {
				logging.Errorf("industry structures: load PI fees for user %d: %v", userID, ferr)
			} else {
				v.PIFees = fees
			}
		}
	}
	formHull, formME, formTE := industryfac.RaitaruTypeID, reactionplan.RigT2, reactionplan.RigT2
	editID, _ := strconv.ParseInt(q.Get("edit"), 10, 64)
	mapID, _ := strconv.ParseInt(q.Get("map"), 10, 64)
	if mapID == 0 {
		// Legacy links used ?corp=, but only the location identity is mapped.
		mapID, _ = strconv.ParseInt(q.Get("corp"), 10, 64)
	}
	fromStructID, _ := strconv.ParseInt(q.Get("structure_id"), 10, 64)

	observed, observedByID := app.observedLocationMap(ctx, userID)
	savedCount := 0
	if userID != 0 {
		rows, err := app.queries.ListUserIndustryFacilities(ctx, userID)
		if err != nil {
			logging.Errorf("industry structures: list for user %d: %v", userID, err)
		}
		savedCount = len(rows)
		for _, r := range rows {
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
			row.Mapping = "Unbound"
			row.LegacyTier = r.RigFitMode != "exact"
			if r.RigFitMode == "exact" {
				row.Mat, row.Time = "Product-specific", "—"
				row.Rigs = ""
				rigRows, rigErr := app.pool.Query(ctx, `SELECT COALESCE(t.name,'Rig #'||r.rig_type_id)
					FROM industry_facility_rigs r LEFT JOIN sde_types t ON t.type_id=r.rig_type_id
					WHERE r.facility_id=$1 ORDER BY r.slot`, r.ID)
				if rigErr != nil {
					logging.Errorf("industry structures: read exact rig names: %v", rigErr)
					row.Rigs = "Exact rigs unavailable"
				} else {
					var names []string
					for rigRows.Next() {
						var name string
						if err := rigRows.Scan(&name); err != nil {
							row.Rigs = "Exact rigs unavailable"
							break
						}
						names = append(names, name)
					}
					if err := rigRows.Err(); err != nil {
						row.Rigs = "Exact rigs unavailable"
					}
					rigRows.Close()
					if row.Rigs == "" {
						if len(names) == 0 {
							row.Rigs = "No exact rigs saved"
						} else {
							row.Rigs = strings.Join(names, "\n")
						}
					}
				}
			}
			row.Badge, row.BadgeKey = "Saved", "saved"
			if r.IsDefault {
				row.Badge, row.BadgeKey = "Default", "default"
			}
			row.EditHref = industryStructuresPath + "?edit=" + strconv.FormatInt(r.ID, 10) + "#st-form"
			if r.StructureID.Valid && r.StructureID.Int64 > 0 {
				row.StructureID = r.StructureID.Int64
				if loc, ok := observedByID[row.StructureID]; ok {
					row.Mapping = loc.Name
				} else {
					row.Mapping = fmt.Sprintf("Mapped location #%d (unavailable)", row.StructureID)
				}
			} else if row.Warn == "" {
				row.Warn = "Unbound: no ESI location mapped"
			}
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
					ID:              r.ID,
					Name:            r.Name,
					System:          io.System,
					Tax:             trimStructFloat(r.FacilityTaxPct),
					CourierISK:      trimStructFloat(r.CourierIsk),
					CourierM3:       trimStructFloat(r.CourierM3),
					CourierPct:      trimStructFloat(r.CourierJitaSellPct),
					Default:         r.IsDefault,
					EligibleForAuto: r.EligibleForAuto,
					Title:           "Edit " + r.Name,
					RigFitMode:      r.RigFitMode,
					ExactFit:        r.RigFitMode == "exact",
					ServiceMode:     r.ServiceFitMode,
					HullID:          r.HullTypeID,
				}
				if r.RigFitMode == "exact" {
					rigRows, rigErr := app.pool.Query(ctx, `SELECT r.slot,r.rig_type_id,COALESCE(t.name,'')
						FROM industry_facility_rigs r LEFT JOIN sde_types t ON t.type_id=r.rig_type_id
						WHERE r.facility_id=$1 ORDER BY r.slot`, r.ID)
					if rigErr != nil {
						v.Form.RigLoadError = true
						logging.Errorf("industry structures: read exact rigs: %v", rigErr)
					} else {
						var rigIDs []int64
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
								rigIDs = append(rigIDs, rigID)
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
						if !v.Form.RigLoadError && len(rigIDs) > 0 {
							families, ferr := industryfac.RigFamilyLabels(ctx, app.pool, rigIDs)
							if ferr != nil {
								logging.Errorf("industry structures: rig families: %v", ferr)
							} else {
								for i := range v.Form.RigSlots {
									if v.Form.RigSlots[i].ID == "" {
										continue
									}
									rigID, perr := strconv.ParseInt(v.Form.RigSlots[i].ID, 10, 64)
									if perr == nil {
										v.Form.RigSlots[i].Families = families[rigID]
									}
								}
							}
						}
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

		// Prefill only location identity for a newly mapped facility. No
		// observed rig, service, tax, SCI or bonus is copied.
		if editID == 0 {
			mappingID := mapID
			if mappingID == 0 {
				mappingID = fromStructID
			}
			if mappingID > 0 {
				if loc, ok := observedByID[mappingID]; ok {
					v.Form.StructureID = loc.StructureID
					if rawName := strings.TrimSpace(q.Get("name")); rawName != "" {
						v.Form.Name = rawName
					} else {
						v.Form.Name = loc.Name
					}
					if rawSys := strings.TrimSpace(q.Get("system")); rawSys != "" {
						v.Form.System = rawSys
					} else {
						v.Form.System = loc.System
					}
					if industryfac.IsComplex(loc.HullID) || industryfac.IsRefinery(loc.HullID) {
						formHull = loc.HullID
					}
					v.Form.HullID = formHull
					v.Form.Title = "Add a facility for " + loc.Name
				} else if mappingID > 0 && fromStructID > 0 {
					// Keep compatibility with Profit's prefill link while
					// accepting any positive unbound mapping for review.
					v.Form.StructureID = mappingID
					if rawName := strings.TrimSpace(q.Get("name")); rawName != "" {
						v.Form.Name = rawName
					} else if title := app.econLocationTitle(ctx, mappingID); title != "" && !strings.HasPrefix(title, "Structure #") {
						v.Form.Name = title
					}
					if sc, err := app.queries.GetStructureContext(ctx, mappingID); err == nil {
						if sc.SystemID > 0 {
							if sys, serr := app.queries.GetSDESystem(ctx, sc.SystemID); serr == nil && sys.Name != "" {
								v.Form.System = sys.Name
							}
						}
						if industryfac.IsComplex(sc.TypeID) || industryfac.IsRefinery(sc.TypeID) {
							formHull = sc.TypeID
							v.Form.HullID = formHull
						}
					}
					if rawSys := strings.TrimSpace(q.Get("system")); rawSys != "" {
						v.Form.System = rawSys
					}
					if v.Form.Name != "" {
						v.Form.Title = "Add a facility for " + v.Form.Name
					}
				}
			}
		}
	}

	// Service choices are available for both new and edit forms. A new form
	// has no saved selections and uses the selected hull and current system
	// band; an unknown system falls back to high security conservatively.
	if v.Form.ID == 0 {
		v.Form.HullID = formHull
		band := "high"
		if sysText := strings.TrimSpace(v.Form.System); sysText != "" {
			if sysID, security, ok := app.industryFormSystem(ctx, sysText); ok {
				band = string(reactionplan.BandOf(security, reactionplan.IsWormholeSystem(sysID)))
			}
		}
		v.Form.Services, v.Form.ServiceError = app.industryServiceChoicesFor(ctx, formHull, band)
	} else {
		v.Form.Services, v.Form.ServiceError = app.industryServiceChoices(ctx, userID, v.Form.ID, v.Form.HullID)
	}

	// Mapping options include discovered locations and preserve an existing
	// saved mapping if that location is temporarily unavailable.
	hasMapping := v.Form.StructureID > 0
	for _, loc := range observed {
		label := loc.Name
		if loc.System != "" {
			label += " — " + loc.System
		}
		label += " (#" + strconv.FormatInt(loc.StructureID, 10) + ")"
		v.Form.MappingOptions = append(v.Form.MappingOptions, industryStructChoice{
			Key: strconv.FormatInt(loc.StructureID, 10), Label: label, On: hasMapping && loc.StructureID == v.Form.StructureID,
		})
	}
	if hasMapping {
		found := false
		for _, option := range v.Form.MappingOptions {
			if option.On {
				found = true
				break
			}
		}
		if !found {
			v.Form.MappingOptions = append(v.Form.MappingOptions, industryStructChoice{
				Key:   strconv.FormatInt(v.Form.StructureID, 10),
				Label: fmt.Sprintf("Mapped location #%d (unavailable)", v.Form.StructureID), On: true,
			})
		}
	}

	v.Form.Open = q.Get("new") == "1" || editID > 0 || mapID > 0 || fromStructID > 0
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
	for _, x := range rigs {
		v.MERigs = append(v.MERigs, industryStructChoice{Key: string(x.r), Label: x.me, On: x.r == formME})
		v.TERigs = append(v.TERigs, industryStructChoice{Key: string(x.r), Label: x.te, On: x.r == formTE})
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

// industryFormSystem resolves a form system value (numeric system ID or exact
// name) to its system ID and security. Unknown systems report ok=false.
func (app *Application) industryFormSystem(ctx context.Context, sysText string) (int64, float64, bool) {
	sysText = strings.TrimSpace(sysText)
	if sysText == "" {
		return 0, 0, false
	}
	if n, err := strconv.ParseInt(sysText, 10, 64); err == nil {
		row, err := app.queries.GetSDESystem(ctx, n)
		if err != nil {
			return 0, 0, false
		}
		return row.SystemID, row.Security, true
	}
	row, err := app.queries.GetSDESystemByName(ctx, sysText)
	if err != nil {
		return 0, 0, false
	}
	return row.SystemID, row.Security, true
}

// industryServiceChoices builds checkbox choices for an existing facility,
// starting from the facility's saved service assumptions.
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
	return app.industryServiceChoicesInTx(ctx, tx, hullID, band, saved, savedOrder)
}

// industryServiceChoicesFor builds checkbox choices for a new facility with
// no saved selections, using the selected hull and the form's system band.
func (app *Application) industryServiceChoicesFor(ctx context.Context, hullID int64, band string) ([]industryServiceChoice, bool) {
	tx, err := app.pool.Begin(ctx)
	if err != nil {
		return nil, true
	}
	defer tx.Rollback(ctx) //nolint:errcheck
	return app.industryServiceChoicesInTx(ctx, tx, hullID, band, map[int64]string{}, nil)
}

func (app *Application) industryServiceChoicesInTx(ctx context.Context, tx pgx.Tx, hullID int64, band string, saved map[int64]string, savedOrder []int64) ([]industryServiceChoice, bool) {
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

// handleIndustryStructurePIFeesSave stores the account-wide Planetary Industry
// customs and courier assumptions shown under My structures. They are shared
// by Pipelines and are not tied to any saved structure or location.
func (app *Application) handleIndustryStructurePIFeesSave(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	userID := app.userID(ctx)
	back := app.flashBack(w, r, industryStructuresPath)
	if userID <= 0 || r.ParseForm() != nil {
		back("That form didn't come through. Try again.")
		return
	}
	f := r.PostForm
	value := func(name string, def float64) (float64, bool) {
		raw := strings.TrimSpace(f.Get(name))
		if raw == "" {
			return def, true
		}
		v, err := strconv.ParseFloat(raw, 64)
		return v, err == nil && !math.IsNaN(v) && !math.IsInf(v, 0)
	}
	customsPct, okCustoms := value("customs_pct", 0)
	if !okCustoms || customsPct < 0 || customsPct > 100 {
		back("PI customs tax is a percent from 0 to 100.")
		return
	}
	courierISK, okISK := value("courier_isk", 0)
	courierM3, okM3 := value("courier_m3", 1)
	courierPct, okPct := value("courier_pct", 0)
	if !okISK || courierISK < 0 || !okM3 || courierM3 <= 0 || !okPct || courierPct < 0 {
		back("Courier ISK and percentage must be non-negative, and volume must be greater than zero.")
		return
	}
	tx, err := app.pool.Begin(ctx)
	if err != nil {
		back("Couldn't save PI fees right now.")
		return
	}
	defer tx.Rollback(ctx) //nolint:errcheck
	fees := pipeline.PIFees{CustomsPct: customsPct, CourierISK: courierISK, CourierM3: courierM3, CourierPct: courierPct}
	if err := pipeline.SavePIFees(ctx, tx, userID, fees); err != nil {
		logging.Errorf("industry structures: save PI fees for user %d: %v", userID, err)
		back("Couldn't save PI fees right now.")
		return
	}
	if err := tx.Commit(ctx); err != nil {
		logging.Errorf("industry structures: commit PI fees for user %d: %v", userID, err)
		back("Couldn't save PI fees right now.")
		return
	}
	back("Saved PI fees.")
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
	back("Saved exact rig slots. Build Planner uses exact manufacturing factors; Reactions does not yet apply exact reactor rigs.")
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
	if n, err := strconv.ParseInt(strings.TrimSpace(f.Get("structure_id")), 10, 64); err == nil && n > 0 {
		sid = sql.NullInt64{Int64: n, Valid: true}
	}
	activity := "manufacturing"
	if industryfac.IsRefinery(hull) {
		activity = "reaction"
	}
	me, te := string(reactionplan.ParseRig(f.Get("me"))), string(reactionplan.ParseRig(f.Get("te")))
	isDefault := f.Get("default") == "1"
	// The hidden auto_present marker distinguishes an explicit eligibility
	// choice from older forms that did not submit the field. When the field
	// is absent, updates keep the saved value and inserts default to true.
	eligibleForAuto := f.Get("auto_present") != "1" || f.Get("eligible_for_auto") == "1"
	id, _ := strconv.ParseInt(f.Get("id"), 10, 64)

	// Unified rig fields. Three rig_slot inputs always travel with the unified
	// form; older callers that omit them keep the saved exact fitting intact.
	rigValues, rigFieldsPresent := f["rig_slot"]
	exactRequested := f.Get("exact_fit") == "1"
	var rigs []industryfac.FittedRig
	if rigFieldsPresent {
		if len(rigValues) != 3 {
			back("Invalid rig fitting.")
			return
		}
		rigs, err = parseStructureRigSlots(rigValues)
		if err != nil {
			back("Invalid rig fitting.")
			return
		}
	} else if exactRequested {
		back("Invalid rig fitting.")
		return
	}
	saveExact := exactRequested || len(rigs) > 0

	// Unified service assumptions: the hidden services marker distinguishes
	// "explicitly selected (possibly none)" from "field not submitted".
	servicesProvided := f.Get("services") == "1"
	var serviceIDs []int64
	if servicesProvided {
		if len(f["service"]) > 8 {
			back("Invalid service fitting.")
			return
		}
		seen := map[int64]bool{}
		for _, raw := range f["service"] {
			serviceID, perr := strconv.ParseInt(raw, 10, 64)
			if perr != nil || serviceID <= 0 || seen[serviceID] {
				back("Invalid service fitting.")
				return
			}
			seen[serviceID] = true
			serviceIDs = append(serviceIDs, serviceID)
		}
	}

	_, observedByID := app.observedLocationMap(ctx, userID)
	tx, err := app.pool.Begin(ctx)
	if err != nil {
		back("Couldn't save that right now.")
		return
	}
	defer tx.Rollback(ctx) //nolint:errcheck
	q := app.queries.WithTx(tx)
	var mode, serviceMode string
	var oldEligibleForAuto bool
	if id > 0 {
		var previousSID sql.NullInt64
		if err = tx.QueryRow(ctx, `SELECT rig_fit_mode,service_fit_mode,structure_id,eligible_for_auto FROM user_industry_facilities
			WHERE id=$1 AND user_id=$2 FOR UPDATE`, id, userID).Scan(&mode, &serviceMode, &previousSID, &oldEligibleForAuto); err != nil {
			back("That structure is not available.")
			return
		}
		if sid.Valid && (!previousSID.Valid || sid.Int64 != previousSID.Int64) {
			if _, ok := observedByID[sid.Int64]; !ok {
				back("Pick an ESI location available to your linked characters, or leave the mapping unbound.")
				return
			}
		}
		if !rigFieldsPresent && mode == "exact" {
			rows, rerr := tx.Query(ctx, `SELECT slot,rig_type_id FROM industry_facility_rigs WHERE facility_id=$1 ORDER BY slot`, id)
			if rerr != nil {
				back("Couldn't verify the saved rig fitting.")
				return
			}
			var savedRigs []industryfac.FittedRig
			for rows.Next() {
				var rig industryfac.FittedRig
				if rerr = rows.Scan(&rig.Slot, &rig.TypeID); rerr != nil {
					break
				}
				savedRigs = append(savedRigs, rig)
			}
			if rerr == nil {
				rerr = rows.Err()
			}
			rows.Close()
			if rerr != nil || industryfac.ValidateExactRigFit(ctx, tx, hull, savedRigs) != nil {
				back("The saved exact rigs do not fit this hull. Change the rig slots first.")
				return
			}
		}
		if !servicesProvided && serviceMode == "assumed" {
			rows, rerr := tx.Query(ctx, `SELECT service_type_id FROM industry_facility_services WHERE facility_id=$1 ORDER BY slot`, id)
			if rerr != nil {
				back("Couldn't verify the saved service assumptions.")
				return
			}
			var ids []int64
			for rows.Next() {
				var serviceID int64
				if rerr = rows.Scan(&serviceID); rerr != nil {
					break
				}
				ids = append(ids, serviceID)
			}
			if rerr == nil {
				rerr = rows.Err()
			}
			rows.Close()
			if rerr != nil {
				back("Couldn't verify the saved service assumptions.")
				return
			}
			hullFacts, services, ferr := industryfac.ServiceFitFacts(ctx, tx, hull, ids, string(band))
			if ferr != nil || industryrules.ValidateServiceFit(hullFacts, services) != nil {
				back("The saved service assumptions do not fit this hull or system.")
				return
			}
		}
		if f.Get("auto_present") != "1" {
			eligibleForAuto = oldEligibleForAuto
		}
		err = q.UpdateUserIndustryFacility(ctx, db.UpdateUserIndustryFacilityParams{
			ID: id, UserID: userID, Name: name, StructureID: sid, SystemID: sys.SystemID, HullTypeID: hull, Activity: activity,
			MeRig: me, TeRig: te, FacilityTaxPct: tax, SciOverridePct: sci, IsDefault: isDefault,
			CourierIsk: courierISK, CourierM3: courierM3, CourierJitaSellPct: courierPct,
			EligibleForAuto: eligibleForAuto,
		})
	} else {
		if sid.Valid {
			if _, ok := observedByID[sid.Int64]; !ok {
				back("Pick an ESI location available to your linked characters, or leave the mapping unbound.")
				return
			}
		}
		rows, lerr := q.ListUserIndustryFacilities(ctx, userID)
		if lerr == nil && len(rows) >= maxSavedStructures {
			back("You have " + strconv.Itoa(maxSavedStructures) + " saved structures: delete one first.")
			return
		}
		id, err = q.InsertUserIndustryFacility(ctx, db.InsertUserIndustryFacilityParams{
			UserID: userID, Name: name, StructureID: sid, SystemID: sys.SystemID, HullTypeID: hull, Activity: activity,
			MeRig: me, TeRig: te, FacilityTaxPct: tax, SciOverridePct: sci, IsDefault: isDefault,
			CourierIsk: courierISK, CourierM3: courierM3, CourierJitaSellPct: courierPct,
			EligibleForAuto: eligibleForAuto,
		})
	}
	if err == nil && isDefault {
		err = q.ClearUserIndustryFacilityDefault(ctx, db.ClearUserIndustryFacilityDefaultParams{UserID: userID, Activity: activity, ID: id})
	}
	if err != nil {
		logging.Errorf("industry structures: save for user %d: %v", userID, err)
		back("Couldn't save that right now.")
		return
	}

	// Apply exact rig changes in the same transaction as the facility row so
	// any invalid fit rolls back the whole save.
	if rigFieldsPresent {
		if saveExact {
			if fitErr := industryfac.SaveExactRigFit(ctx, tx, userID, id, rigs); fitErr != nil {
				logging.Errorf("industry structures: unified exact rig save: %v", fitErr)
				back("The exact rig fitting is invalid. Check the hull, rig sizes, slots, calibration and group limits.")
				return
			}
		} else if clearErr := industryfac.ClearExactRigFit(ctx, tx, userID, id); clearErr != nil {
			logging.Errorf("industry structures: clear exact rig fit: %v", clearErr)
			back("Couldn't save that right now.")
			return
		}
	}
	if servicesProvided {
		if svcErr := industryfac.SaveAssumedServices(ctx, tx, userID, id, serviceIDs); svcErr != nil {
			logging.Errorf("industry structures: unified service assumptions: %v", svcErr)
			back("The service assumptions are unavailable or do not fit this hull and system.")
			return
		}
	}

	if err = tx.Commit(ctx); err != nil {
		logging.Errorf("industry structures: commit save for user %d: %v", userID, err)
		back("Couldn't save that right now.")
		return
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
	if err := app.queries.DeleteUserIndustryFacility(ctx, db.DeleteUserIndustryFacilityParams{ID: id, UserID: userID}); err != nil {
		logging.Errorf("industry structures: delete %d for user %d: %v", id, userID, err)
		back("Couldn't delete that right now.")
		return
	}
	back("Deleted.")
}
