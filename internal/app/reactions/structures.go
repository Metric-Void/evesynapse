package reactions

import (
	"context"
	"database/sql"
	"math"
	"net/http"
	"strconv"
	"strings"

	"evesynapse/internal/app/industryfac"
	"evesynapse/internal/app/module"
	db "evesynapse/internal/db/sqlc"
	"evesynapse/internal/logging"
	"evesynapse/internal/reactionplan"
)

// Engineering complex hulls (SDE type IDs), saved for the Build
// Planner.
const (
	raitaruTypeID int64 = 35825
	azbelTypeID   int64 = 35826
	sotiyoTypeID  int64 = 35827
)

// maxSavedStructures caps one account's saved structures.
const maxSavedStructures = 50

var hullChoices = []struct {
	id    int64
	label string
}{
	{reactionplan.TataraTypeID, "Tatara (refinery, -25% reaction time)"},
	{reactionplan.AthanorTypeID, "Athanor (refinery)"},
	{sotiyoTypeID, "Sotiyo (engineering complex)"},
	{azbelTypeID, "Azbel (engineering complex)"},
	{raitaruTypeID, "Raitaru (engineering complex)"},
}

func isRefinery(hull int64) bool {
	return hull == reactionplan.AthanorTypeID || hull == reactionplan.TataraTypeID
}

// structuresView is the My Structures page.
type structuresView struct {
	SignedIn bool
	Rows     []structRow
	Form     structForm
	Hulls    []pill
	MERigs   []pill
	TERigs   []pill
	Full     bool
}

type structRow struct {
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

type structForm struct {
	ID          int64
	StructureID int64
	Name        string
	System      string
	Tax         string
	SCI         string
	Default     bool
	Title       string
}

func handleStructures(deps module.Deps) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		ctx := r.Context()
		q := r.URL.Query()
		p := newPageCtx(ctx, deps, q, structuresPath)
		data := &PageData{ShellData: deps.PageShell(ctx), Ctx: p, Structures: buildStructures(ctx, p)}
		deps.Render(ctx, w, http.StatusOK, "reactions_structures.html", data)
	}
}

func buildStructures(ctx context.Context, p *pageCtx) *structuresView {
	v := &structuresView{SignedIn: p.userID != 0, Form: structForm{Title: "Add a structure", Tax: "0"}}
	formHull, formME, formTE := reactionplan.TataraTypeID, reactionplan.RigT2, reactionplan.RigT2
	editID, _ := strconv.ParseInt(p.q.Get("edit"), 10, 64)
	fromCorp, _ := strconv.ParseInt(p.q.Get("corp"), 10, 64)
	saved := 0
	if p.userID != 0 {
		rows, err := p.deps.DB().ListUserIndustryFacilities(ctx, p.userID)
		if err != nil {
			logging.Errorf("reactions: list structures for user %d: %v", p.userID, err)
		}
		saved = len(rows)
		for _, r := range rows {
			f := reactionplan.Facility{Hull: r.HullTypeID, MERig: reactionplan.ParseRig(r.MeRig), TERig: reactionplan.ParseRig(r.TeRig), Tax: r.FacilityTaxPct / 100}
			io := industryfac.System(ctx, p.deps, r.SystemID, f, r.SciOverridePct)
			o := facilityOption{Fac: io.Fac, System: io.System, SCIKnown: io.SCIKnown, SCINote: io.SCINote, Warn: io.Warn}
			if !isRefinery(r.HullTypeID) {
				o.Warn = ""
			}
			row := p.structRow(o, r.Name, isRefinery(r.HullTypeID))
			row.ID, row.Saved = r.ID, true
			row.Badge, row.BadgeKey = "Saved", "saved"
			if r.IsDefault {
				row.Badge, row.BadgeKey = "Default", "default"
			}
			row.EditHref = p.href(structuresPath, map[string]string{"edit": itoa(r.ID)}) + "#st-form"
			v.Rows = append(v.Rows, row)
			if r.ID == editID {
				formHull, formME, formTE = r.HullTypeID, reactionplan.ParseRig(r.MeRig), reactionplan.ParseRig(r.TeRig)
				v.Form = structForm{ID: r.ID, Name: r.Name, System: o.System, Tax: trimFloat(r.FacilityTaxPct), Default: r.IsDefault, Title: "Edit " + r.Name}
				if r.StructureID.Valid {
					v.Form.StructureID = r.StructureID.Int64
				}
				if r.SciOverridePct.Valid {
					v.Form.SCI = trimFloat(r.SciOverridePct.Float64)
				}
			}
		}
	}
	for i, ro := range p.refineries {
		if ro.Group != industryfac.GroupCorp {
			continue
		}
		o, sid, name := p.Facilities[i], ro.StructureID, ro.Name
		row := p.structRow(o, name, true)
		row.Badge, row.BadgeKey = "Corp", "corp"
		if !ro.RigsKnown {
			row.Rigs = "Rigs not on file"
		}
		row.EditHref = p.href(structuresPath, map[string]string{"corp": itoa(sid)}) + "#st-form"
		v.Rows = append(v.Rows, row)
		if sid == fromCorp && editID == 0 {
			formHull = o.Fac.Hull
			if ro.RigsKnown {
				formME, formTE = o.Fac.MERig, o.Fac.TERig
			}
			v.Form = structForm{StructureID: sid, Name: name, System: o.System, Tax: "0", Title: "Save " + name + " with its rigs and tax"}
		}
	}
	v.Full = saved >= maxSavedStructures && v.Form.ID == 0
	for _, h := range hullChoices {
		v.Hulls = append(v.Hulls, pill{Key: itoa(h.id), Label: h.label, On: h.id == formHull})
	}
	rigs := []struct {
		r  reactionplan.RigTier
		me string
		te string
	}{{reactionplan.RigNone, "No ME rig", "No TE rig"}, {reactionplan.RigT1, "T1 ME rig (2%)", "T1 TE rig (20%)"}, {reactionplan.RigT2, "T2 ME rig (2.4%)", "T2 TE rig (24%)"}}
	for _, r := range rigs {
		v.MERigs = append(v.MERigs, pill{Key: string(r.r), Label: r.me, On: r.r == formME})
		v.TERigs = append(v.TERigs, pill{Key: string(r.r), Label: r.te, On: r.r == formTE})
	}
	return v
}

func (p *pageCtx) structRow(o facilityOption, name string, refinery bool) structRow {
	f := o.Fac
	row := structRow{Name: name, System: o.System, Band: f.Band.Label(), BandKey: string(f.Band), Hull: hullName(f.Hull),
		Rigs: "ME " + rigLabel(f.MERig) + " / TE " + rigLabel(f.TERig), Tax: pct(f.Tax*100, 2), SCI: "-", Mat: "-", Time: "-", Warn: o.Warn}
	if o.SCIKnown {
		row.SCI = pct(f.SCI*100, 2)
	}
	if refinery {
		row.Mat = pct(-(1-f.MaterialFactor())*100, 2)
		row.Time = pct(-(1-f.TimeFactor(p.Level))*100, 1)
	}
	return row
}

func trimFloat(v float64) string { return strconv.FormatFloat(v, 'f', -1, 64) }

// handleStructureSave adds or updates a saved structure.
func handleStructureSave(deps module.Deps) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		ctx := r.Context()
		userID := deps.UserID(ctx)
		back := deps.FlashBack(w, r, structuresPath)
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
		for _, h := range hullChoices {
			known = known || h.id == hull
		}
		if !known {
			back("Pick a refinery or engineering complex hull.")
			return
		}
		sysText := strings.TrimSpace(f.Get("system"))
		q := deps.DB()
		var sys struct {
			SystemID int64
			Security float64
		}
		var err error
		if n, perr := strconv.ParseInt(sysText, 10, 64); perr == nil {
			var row db.GetSDESystemRow
			row, err = q.GetSDESystem(ctx, n)
			sys.SystemID, sys.Security = row.SystemID, row.Security
		} else {
			var row db.GetSDESystemByNameRow
			row, err = q.GetSDESystemByName(ctx, sysText)
			sys.SystemID, sys.Security = row.SystemID, row.Security
		}
		if err != nil || sysText == "" {
			back("No solar system is named \"" + sysText + "\".")
			return
		}
		band := reactionplan.BandOf(sys.Security, reactionplan.IsWormholeSystem(sys.SystemID))
		if isRefinery(hull) && band == reactionplan.High {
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
		if isRefinery(hull) {
			activity = "reaction"
		}
		me, te := string(reactionplan.ParseRig(f.Get("me"))), string(reactionplan.ParseRig(f.Get("te")))
		isDefault := f.Get("default") == "1"
		id, _ := strconv.ParseInt(f.Get("id"), 10, 64)
		if id > 0 {
			err = q.UpdateUserIndustryFacility(ctx, db.UpdateUserIndustryFacilityParams{
				ID: id, UserID: userID, Name: name, StructureID: sid, SystemID: sys.SystemID, HullTypeID: hull, Activity: activity,
				MeRig: me, TeRig: te, FacilityTaxPct: tax, SciOverridePct: sci, IsDefault: isDefault,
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
			})
		}
		if err == nil && isDefault {
			err = q.ClearUserIndustryFacilityDefault(ctx, db.ClearUserIndustryFacilityDefaultParams{UserID: userID, Activity: activity, ID: id})
		}
		if err != nil {
			logging.Errorf("reactions: save structure for user %d: %v", userID, err)
			back("Couldn't save that right now.")
			return
		}
		back("Saved " + name + ".")
	}
}

// handleStructureDelete deletes a saved structure.
func handleStructureDelete(deps module.Deps) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		ctx := r.Context()
		userID := deps.UserID(ctx)
		back := deps.FlashBack(w, r, structuresPath)
		id, _ := strconv.ParseInt(r.FormValue("id"), 10, 64)
		if userID == 0 || id <= 0 {
			back("That form didn't come through. Try again.")
			return
		}
		if err := deps.DB().DeleteUserIndustryFacility(ctx, db.DeleteUserIndustryFacilityParams{ID: id, UserID: userID}); err != nil {
			logging.Errorf("reactions: delete structure %d for user %d: %v", id, userID, err)
			back("Couldn't delete that right now.")
			return
		}
		back("Deleted.")
	}
}
