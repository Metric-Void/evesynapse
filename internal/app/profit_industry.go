package app

// Per-blueprint industry P&L (schema 113). Three figures per
// blueprint over the same runs:
//
//   - (a) realized: what the units actually sold (or marked lost)
//     brought, less their tax and each unit's share of its job's cost:
//     the materials as FIFO consumed them from the pool's stock when
//     the job was installed (any no lot covered at the install-day
//     price, flagged), plus the job cost ESI reports;
//   - (b) at the time: inputs at the install-day stat pack, output at
//     the delivery-day house price, the job cost as paid;
//   - (c) at today's prices: the same runs' recipe at today's stat
//     pack, in the region and on the side the player chose, less tax
//     and broker fees at the pool's observed rates and the job cost
//     scaled by how the inputs' value moved since.
//
// ESI reports neither the materials a job consumed nor the ME it ran
// at: materials are derived from the SDE recipe, the ME read when the
// job is first seen delivered (a blueprint cannot be researched while
// it runs a job) and the facility's material bonus the player
// declared, each stamped with its source. Recipe values are shared:
// one row per region, blueprint, ME and bonus, rewritten when the
// region's sweep completes.

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	json "github.com/goccy/go-json"
	"math"
	"strconv"
	"time"

	"evesynapse/internal/app/industryfac"
	"evesynapse/internal/app/module"
	db "evesynapse/internal/db/sqlc"
	"evesynapse/internal/esi"
	"evesynapse/internal/logging"
	"evesynapse/internal/reactionplan"
	"github.com/jackc/pgx/v5"
)

// jobMaterialQty is one recipe line for a job's runs: at least one
// unit per run, after ME and the facility's material bonus.
func jobMaterialQty(base, runs, me int64, bonusPct float64) int64 {
	factor := (1 - float64(min(max(me, 0), 10))/100) * (1 - math.Min(math.Max(bonusPct, 0), 50)/100)
	return max(runs, int64(math.Ceil(float64(base*runs)*factor)))
}

// resolvedFacilityBonus is the material reduction Profit applies at
// one facility_id, resolving manual Profit overrides first, then mapped
// legacy user-defined facilities in My Structures. Exact rig fits are
// product-specific: Profit never flattens them into a scalar bonus, and
// detected corporation structures are read-only location observations that
// never supply a bonus.
type resolvedFacilityBonus struct {
	Bonus      float64 // percent (0..50)
	Source     string  // "user_declared" | "saved_structure" | "exact_product_specific" | "ambiguous_mapping"
	Label      string  // structure name when sourced from My Structures
	EditHref   string  // /industry/structures/ edit link
	Manual     bool    // true when backed by industry_facility_bonuses
	SavedID    int64   // user_industry_facilities.id for product-specific resolution
	Activity   string  // "manufacturing" or "reaction" when from a saved facility
	Candidates int     // saved facilities mapped to this location
}

// facilityBonusState is one read of the pilot's mapped user facilities and
// explicit Profit overrides. Landed jobs resolve it by both facility and job
// activity; Profit's facility list resolves one row per location.
type facilityBonusState struct {
	saved  map[int64][]db.UserIndustryFacility
	manual map[int64]float64
}

func (app *Application) loadFacilityBonusState(ctx context.Context, userID int64) facilityBonusState {
	st := facilityBonusState{saved: map[int64][]db.UserIndustryFacility{}, manual: map[int64]float64{}}
	if userID == 0 {
		return st
	}
	if saved, err := app.queries.ListUserIndustryFacilities(ctx, userID); err == nil {
		for _, r := range saved {
			if !r.StructureID.Valid || r.StructureID.Int64 <= 0 {
				continue
			}
			st.saved[r.StructureID.Int64] = append(st.saved[r.StructureID.Int64], r)
		}
	}
	if rows, err := app.queries.ListUserFacilityBonuses(ctx, userID); err == nil {
		for _, b := range rows {
			st.manual[b.FacilityID] = b.MaterialBonus
		}
	}
	return st
}

// jobActivityName maps a Profit ledger job activity to the saved-facility
// activity whose assumption applies. Reaction jobs are 11 in ESI and 9 in
// the SDE; both use a refinery's reaction assumption. Invention (8) and
// unknown activities have no structure material bonus here.
func jobActivityName(activityID int64) string {
	switch activityID {
	case 1:
		return "manufacturing"
	case 9, 11:
		return "reaction"
	default:
		return ""
	}
}

// savedFacilityBonus computes a legacy tier-only saved facility's
// material bonus. Exact rig fits are returned as a labeled product-specific
// marker with no scalar bonus instead of being flattened to legacy tiers.
func (app *Application) savedFacilityBonus(ctx context.Context, r db.UserIndustryFacility, extraCandidates int) resolvedFacilityBonus {
	b := resolvedFacilityBonus{
		Label:      r.Name,
		EditHref:   industryStructuresPath + "?edit=" + strconv.FormatInt(r.ID, 10) + "#st-form",
		SavedID:    r.ID,
		Activity:   r.Activity,
		Candidates: extraCandidates + 1,
	}
	if r.RigFitMode == "exact" {
		b.Source = "exact_product_specific"
		return b
	}
	f := reactionplan.Facility{Hull: r.HullTypeID, MERig: reactionplan.ParseRig(r.MeRig), TERig: reactionplan.ParseRig(r.TeRig)}
	io := industryfac.SystemForActivity(ctx, app, r.SystemID, r.Activity, f, r.SciOverridePct)
	b.Bonus = industryfac.MaterialBonusPct(r.HullTypeID, f.MERig, io.Fac.Band)
	b.Source = "saved_structure"
	return b
}

func (app *Application) manualFacilityBonus(bonus float64, prev resolvedFacilityBonus) resolvedFacilityBonus {
	out := resolvedFacilityBonus{Bonus: bonus, Source: "user_declared", Manual: true, Label: prev.Label,
		EditHref: prev.EditHref, SavedID: prev.SavedID, Activity: prev.Activity}
	if prev.Candidates == 1 {
		out.Candidates = 1
	}
	return out
}

// resolveFacilityBonusForActivity resolves the assumption for one job at
// facilityID with the given activity ("manufacturing" or "reaction"). A
// manual Profit override is explicit and always wins. Otherwise only a
// single saved facility mapped to this location for that same activity is
// used; duplicate mappings, activity mismatches and exact product-specific
// fits supply no automatic scalar bonus.
func (app *Application) resolveFacilityBonusForActivity(ctx context.Context, st facilityBonusState, facilityID int64, activity string) (resolvedFacilityBonus, bool) {
	if facilityID <= 0 {
		return resolvedFacilityBonus{}, false
	}
	if bonus, ok := st.manual[facilityID]; ok {
		prev := resolvedFacilityBonus{}
		if candidates := st.saved[facilityID]; len(candidates) == 1 {
			prev = resolvedFacilityBonus{Label: candidates[0].Name,
				EditHref: industryStructuresPath + "?edit=" + strconv.FormatInt(candidates[0].ID, 10) + "#st-form",
				SavedID:  candidates[0].ID, Activity: candidates[0].Activity, Candidates: 1}
		}
		return app.manualFacilityBonus(bonus, prev), true
	}
	if activity == "" {
		return resolvedFacilityBonus{}, false
	}
	var matched []db.UserIndustryFacility
	for _, r := range st.saved[facilityID] {
		if r.Activity == activity {
			matched = append(matched, r)
		}
	}
	if len(matched) == 0 {
		return resolvedFacilityBonus{}, false
	}
	if len(matched) > 1 {
		return resolvedFacilityBonus{Source: "ambiguous_mapping", Activity: activity, Candidates: len(matched)}, true
	}
	return app.savedFacilityBonus(ctx, matched[0], 0), true
}

// resolveFacilityBonuses returns one resolution per mapped facility location
// for Profit's facility list. When more than one saved facility maps to the
// same location, no arbitrary row is chosen: the location is marked
// ambiguous unless an explicit manual override applies.
func (app *Application) resolveFacilityBonuses(ctx context.Context, userID int64, _ []int64) map[int64]resolvedFacilityBonus {
	out := map[int64]resolvedFacilityBonus{}
	st := app.loadFacilityBonusState(ctx, userID)
	ids := map[int64]bool{}
	for id := range st.saved {
		ids[id] = true
	}
	for id := range st.manual {
		ids[id] = true
	}
	for id := range ids {
		candidates := st.saved[id]
		if bonus, ok := st.manual[id]; ok {
			prev := resolvedFacilityBonus{}
			if len(candidates) == 1 {
				prev = resolvedFacilityBonus{Label: candidates[0].Name,
					EditHref: industryStructuresPath + "?edit=" + strconv.FormatInt(candidates[0].ID, 10) + "#st-form",
					SavedID:  candidates[0].ID, Activity: candidates[0].Activity, Candidates: 1}
			}
			out[id] = app.manualFacilityBonus(bonus, prev)
			continue
		}
		switch len(candidates) {
		case 0:
			continue
		case 1:
			out[id] = app.savedFacilityBonus(ctx, candidates[0], 0)
		default:
			out[id] = resolvedFacilityBonus{Source: "ambiguous_mapping", Candidates: len(candidates)}
		}
	}
	return out
}

// deliveredRecipe is the SDE formula validated for one delivered job: the
// blueprint and base material rows for manufacturing/reaction, or the
// invention formula runs and datacores. It is fetched once per newly landed
// job and reused for units and material derivation.
type deliveredRecipe struct {
	bp      db.SdeBlueprint
	bpMats  []db.ListSDEBlueprintMaterialsRow
	invRuns int64
	invMats []db.ListSDEInventionMaterialsRow
}

func (r deliveredRecipe) materials(j esi.IndustryJob, me int64, bonus float64) ([]jobMaterial, int64) {
	if j.ActivityID == 8 {
		mats := make([]jobMaterial, 0, len(r.invMats))
		for _, m := range r.invMats {
			mats = append(mats, jobMaterial{typeID: m.MaterialTypeID, base: m.Quantity, qty: m.Quantity * j.Runs})
		}
		return mats, max(j.SuccessfulRuns, 0) * max(r.invRuns, 1)
	}
	runs := j.SuccessfulRuns
	if runs <= 0 {
		runs = j.Runs
	}
	mats := make([]jobMaterial, 0, len(r.bpMats))
	for _, m := range r.bpMats {
		mats = append(mats, jobMaterial{typeID: m.MaterialTypeID, base: m.Quantity, qty: jobMaterialQty(m.Quantity, j.Runs, me, bonus)})
	}
	return mats, runs * max(r.bp.ProductQuantity, 1)
}

// deliveredJobRecipe checks that a delivered job's activity names the
// matching SDE recipe family and product, then returns that recipe once so
// landing does not query the same blueprint twice. Manufacturing (1) must
// name a non-reaction blueprint; reaction jobs use 9 (SDE activity) or 11
// (ESI/My Jobs compatibility) and must name a reaction formula; invention
// (8) must name an SDE invention source/target pair. A missing row
// (pgx.ErrNoRows) or a product/activity mismatch is invalid and skipped; a
// real database error is returned so the caller can retry.
func (app *Application) deliveredJobRecipe(ctx context.Context, j esi.IndustryJob) (deliveredRecipe, bool, error) {
	if j.JobID <= 0 || j.ProductTypeID <= 0 || j.BlueprintTypeID <= 0 {
		return deliveredRecipe{}, false, nil
	}
	switch j.ActivityID {
	case 8:
		runs, err := app.queries.GetSDEInvention(ctx, db.GetSDEInventionParams{BlueprintTypeID: j.BlueprintTypeID, ProductTypeID: j.ProductTypeID})
		if errors.Is(err, pgx.ErrNoRows) {
			return deliveredRecipe{}, false, nil
		}
		if err != nil {
			return deliveredRecipe{}, false, err
		}
		rows, err := app.queries.ListSDEInventionMaterials(ctx, j.BlueprintTypeID)
		if err != nil {
			return deliveredRecipe{}, false, err
		}
		return deliveredRecipe{invRuns: runs, invMats: rows}, true, nil
	case 1, 9, 11:
		bp, err := app.queries.GetSDEBlueprint(ctx, j.BlueprintTypeID)
		if errors.Is(err, pgx.ErrNoRows) {
			return deliveredRecipe{}, false, nil
		}
		if err != nil {
			return deliveredRecipe{}, false, err
		}
		if bp.ProductTypeID != j.ProductTypeID {
			return deliveredRecipe{}, false, nil
		}
		if j.ActivityID == 1 {
			if bp.IsReaction {
				return deliveredRecipe{}, false, nil
			}
		} else if !bp.IsReaction {
			return deliveredRecipe{}, false, nil
		}
		rows, err := app.queries.ListSDEBlueprintMaterials(ctx, j.BlueprintTypeID)
		if err != nil {
			return deliveredRecipe{}, false, err
		}
		return deliveredRecipe{bp: bp, bpMats: rows}, true, nil
	default:
		return deliveredRecipe{}, false, nil
	}
}

// landDeliveredJobs stores the owner's newly delivered manufacturing
// and reaction jobs with their recipe facts: the units made and their
// house value that day (v1's industry line), the materials derived for
// their runs, those inputs at their install-day price, the job cost
// and the estimated item value. It returns the product and material
// types they move and the earliest install among them.
func (app *Application) landDeliveredJobs(ctx context.Context, src ledgerSource, now time.Time) ([]int64, time.Time, error) {
	var jobs esi.IndustryJobs
	if json.Unmarshal([]byte(src.jobs.Payload), &jobs) != nil {
		return nil, time.Time{}, nil
	}
	var delivered []esi.IndustryJob
	var ids []int64
	for _, j := range jobs {
		if j.Status == "delivered" && (j.ActivityID == 1 || j.ActivityID == 9 || j.ActivityID == 11 || j.ActivityID == 8) &&
			j.JobID > 0 && j.ProductTypeID > 0 && j.BlueprintTypeID > 0 {
			delivered = append(delivered, j)
			ids = append(ids, j.JobID)
		}
	}
	if len(delivered) == 0 {
		return nil, time.Time{}, nil
	}
	known, err := app.queries.ListLedgerJobIDs(ctx, db.ListLedgerJobIDsParams{OwnerKind: src.kind, OwnerID: src.ownerID, JobIds: ids})
	if err != nil {
		return nil, time.Time{}, err
	}
	seen := map[int64]bool{}
	for _, id := range known {
		seen[id] = true
	}
	me := map[int64]int64{}
	if src.blueprint != nil {
		var bps esi.Blueprints
		if json.Unmarshal([]byte(src.blueprint.Payload), &bps) == nil {
			for _, b := range bps {
				me[b.ItemID] = b.MaterialEfficiency
			}
		}
	}
	prefs := app.profitPrefsFor(ctx, src.userID)
	bonusState := app.loadFacilityBonusState(ctx, src.userID)
	priceNow := app.lazyHouseValueOf(ctx)

	touched := map[int64]bool{}
	var earliest time.Time
	for _, j := range delivered {
		if seen[j.JobID] {
			continue
		}
		recipe, valid, err := app.deliveredJobRecipe(ctx, j)
		if err != nil {
			return nil, time.Time{}, fmt.Errorf("job %d recipe: %w", j.JobID, err)
		}
		if !valid {
			continue
		}
		at, err := time.Parse(time.RFC3339, j.CompletedDate)
		if err != nil {
			if at, err = time.Parse(time.RFC3339, j.EndDate); err != nil {
				at = now.UTC()
			}
		}
		installed, err := time.Parse(time.RFC3339, j.StartDate)
		if err != nil {
			installed = at
		}
		durSec := j.Duration
		if durSec <= 0 && at.After(installed) {
			durSec = int64(at.Sub(installed).Seconds())
		}
		p := db.UpsertLedgerJobParams{
			OwnerKind: src.kind, OwnerID: src.ownerID, JobID: j.JobID, At: at, ActivityID: j.ActivityID,
			ProductTypeID: j.ProductTypeID, BlueprintTypeID: j.BlueprintTypeID, Runs: j.Runs, MeSource: "unknown",
			BonusSource: "none_assumed", FacilityID: j.FacilityID, InstalledAt: sql.NullTime{Time: installed, Valid: true},
			JobCost: j.Cost, PriceRegion: prefs.IndustryRegion, InputsSource: "unpriced", DurationSeconds: durSec,
		}
		if p.FacilityID == 0 {
			p.FacilityID = j.StationID
		}
		if v, ok := me[j.BlueprintID]; ok {
			p.Me, p.MeSource = v, "at_delivery"
		}
		if j.ActivityID != 8 {
			if b, ok := app.resolveFacilityBonusForActivity(ctx, bonusState, p.FacilityID, jobActivityName(j.ActivityID)); ok {
				switch b.Source {
				case "user_declared", "saved_structure":
					p.MaterialBonus, p.BonusSource = b.Bonus, b.Source
				case "exact_product_specific", "ambiguous_mapping":
					// Product-specific exact fits and duplicate mappings are not
					// flattened to a scalar Profit assumption. Manual overrides are
					// the explicit opt-in and arrive as user_declared.
					p.MaterialBonus, p.BonusSource = 0, "none_assumed"
				}
			}
		}
		if j.ActivityID == 8 {
			// Invention takes its datacores whole: no ME, no structure bonus.
			p.Me, p.MeSource, p.MaterialBonus, p.BonusSource = 0, "unknown", 0, "none_assumed"
		}
		mats, units := recipe.materials(j, p.Me, p.MaterialBonus)
		p.Units = units
		app.priceJob(ctx, &p, mats, priceNow, prefs)
		if j.ActivityID == 8 {
			p.Priced = false // a blueprint copy is never stock to sell
		}
		if err := app.queries.UpsertLedgerJob(ctx, p); err != nil {
			return nil, time.Time{}, err
		}
		if len(mats) > 0 {
			mp := db.UpsertJobMaterialsBatchParams{OwnerKind: src.kind, OwnerID: src.ownerID, JobID: j.JobID}
			for _, m := range mats {
				mp.TypeIds = append(mp.TypeIds, m.typeID)
				mp.Quantities = append(mp.Quantities, m.qty)
				mp.UnitsAtTime = append(mp.UnitsAtTime, m.unitAtTime)
				touched[m.typeID] = true
			}
			if err := app.queries.UpsertJobMaterialsBatch(ctx, mp); err != nil {
				return nil, time.Time{}, err
			}
		}
		touched[j.ProductTypeID] = true
		if earliest.IsZero() || installed.Before(earliest) {
			earliest = installed
		}
	}
	types := make([]int64, 0, len(touched))
	for id := range touched {
		types = append(types, id)
	}
	return types, earliest, nil
}

// jobMaterial is one derived input of a job.
type jobMaterial struct {
	typeID, base, qty int64
	unitAtTime        float64
}

// jobRecipe derives a validated job's inputs and output units from the SDE.
func (app *Application) jobRecipe(ctx context.Context, j esi.IndustryJob, me int64, bonus float64) ([]jobMaterial, int64, error) {
	recipe, ok, err := app.deliveredJobRecipe(ctx, j)
	if err != nil {
		return nil, 0, err
	}
	if !ok {
		return nil, 0, pgx.ErrNoRows
	}
	mats, units := recipe.materials(j, me, bonus)
	return mats, units, nil
}

// priceJob fills a landing job's values: output and materials at the
// house prices now (v1's industry line, which also prices the output
// lot), inputs at the estimated value's close on the install day in
// the player's region (house prices now where a type had no close that
// day, stamped), and the estimated item value from CCP's adjusted
// prices, which only the game's job cost formula uses.
func (app *Application) priceJob(ctx context.Context, p *db.UpsertLedgerJobParams, mats []jobMaterial, priceNow func(int64) (float64, bool), prefs profitPrefs) {
	unit, ok := priceNow(p.ProductTypeID)
	p.Priced = ok && p.Units > 0 && len(mats) > 0
	p.OutputValue = float64(p.Units) * unit
	ids := make([]int64, 0, len(mats))
	for _, m := range mats {
		ids = append(ids, m.typeID)
	}
	day := map[int64]float64{}
	if rows, err := app.queries.ListRegionStatsDailyForTypes(ctx, db.ListRegionStatsDailyForTypesParams{
		RegionID: prefs.IndustryRegion, Day: p.InstalledAt.Time.UTC().Format("2006-01-02"), TypeIds: ids,
	}); err == nil {
		// The day's estimated value close: the one stored price per
		// day (the hub's book on that day is not kept), on either side.
		for _, r := range rows {
			if r.Mark > 0 {
				day[r.TypeID] = r.Mark
			}
		}
	}
	adjusted := map[int64]float64{}
	if rows, err := app.queries.ListAdjustedPrices(ctx, ids); err == nil {
		for _, r := range rows {
			adjusted[r.TypeID] = r.AdjustedPrice
		}
	}
	p.InputsSource = "install_day"
	for i := range mats {
		m := &mats[i]
		now, okNow := priceNow(m.typeID)
		if !okNow {
			p.Priced = false
		}
		p.MaterialsCost += float64(m.qty) * now
		if v, ok := day[m.typeID]; ok {
			m.unitAtTime = v
		} else if okNow {
			m.unitAtTime = now
			if p.InputsSource == "install_day" {
				p.InputsSource = "at_landing"
			}
		} else {
			p.InputsSource = "unpriced"
		}
		p.InputsAtTime += float64(m.qty) * m.unitAtTime
		p.Eiv += adjusted[m.typeID] * float64(m.base*p.Runs)
	}
}

// writeJobSettlements stores what the matching settled for jobs in a
// type's stream from the checkpoint on: the stock each job's materials
// drew (a consumption), and what became of job output (a sale's takes
// from job lots, clean or beside bought stock, or tied by the player;
// units the player sold off-market or marked lost).
func writeJobSettlements(ctx context.Context, qtx *db.Queries, pool ledgerPool, typeID int64, cp time.Time, sales []realizedSale) error {
	if err := qtx.DeleteJobOutputLinksFrom(ctx, db.DeleteJobOutputLinksFromParams{PoolKind: pool.kind, PoolID: pool.id, TypeID: typeID, FromAt: cp}); err != nil {
		return err
	}
	p := db.InsertJobOutputLinksBatchParams{PoolKind: pool.kind, PoolID: pool.id, TypeID: typeID}
	link := func(job int64, kind string, ref, owner int64, at time.Time, units int64, revenue float64) {
		p.JobIds = append(p.JobIds, job)
		p.LinkKinds = append(p.LinkKinds, kind)
		p.RefIds = append(p.RefIds, ref)
		p.OwnerIds = append(p.OwnerIds, owner)
		p.Ats = append(p.Ats, at.UTC().Format(time.RFC3339))
		p.Units = append(p.Units, units)
		p.Revenues = append(p.Revenues, revenue)
	}
	for _, s := range sales {
		switch s.Kind {
		case lotConsume:
			if err := qtx.UpdateJobMaterialFIFO(ctx, db.UpdateJobMaterialFIFOParams{
				OwnerKind: pool.ownerKind, OwnerID: s.Owner, JobID: -s.RefID, TypeID: typeID, FifoQty: s.Quantity, FifoCost: s.Cost,
			}); err != nil {
				return err
			}
		case lotTxn:
			for _, t := range s.Takes {
				if !isJobRef(t.RefID) {
					continue
				}
				kind := "fifo_clean"
				switch {
				case t.RefID == s.PreferRef:
					kind = "linked"
				case t.Mixed:
					kind = "fifo_mixed"
				}
				link(-t.RefID, kind, s.RefID, s.Owner, s.At, t.Quantity, float64(t.Quantity)*s.Unit)
			}
		case lotContract:
			for _, t := range s.Takes {
				if isJobRef(t.RefID) {
					link(-t.RefID, "contract", s.RefID, s.Owner, s.At, t.Quantity, float64(t.Quantity)*s.Unit)
				}
			}
		case lotManualSale, lotLost:
			units := s.Quantity + s.UnmatchedQty
			kind, revenue := "lost", 0.0
			if s.Kind == lotManualSale {
				kind, revenue = "manual_sale", float64(units)*s.Unit
			}
			link(-s.PreferRef, kind, s.RefID, s.Owner, s.At, units, revenue)
		}
	}
	if len(p.JobIds) == 0 {
		return nil
	}
	return qtx.InsertJobOutputLinksBatch(ctx, p)
}

// industryTradeRates are a pool's observed sales tax and broker fee
// rates over the last 90 days, which today's figure charges on output.
func (app *Application) industryTradeRates(ctx context.Context, pool ledgerPool, now time.Time) (tax, broker float64) {
	r, err := app.queries.GetPoolTradeRates(ctx, db.GetPoolTradeRatesParams{OwnerKind: pool.ownerKind, OwnerIds: pool.members, Since: now.AddDate(0, 0, -90)})
	if err != nil || r.Revenue <= 0 {
		return 0, 0
	}
	return math.Min(r.Tax/r.Revenue, 0.15), math.Min(r.Broker/r.Revenue, 0.15)
}

// foldIndustrySummary rewrites a character pool's per-blueprint rows
// and today's figure for them, computing any recipe value they ask
// for that no sweep has stored yet.
func (app *Application) foldIndustrySummary(ctx context.Context, pool ledgerPool, now time.Time) error {
	if pool.ownerKind != ownerChar {
		return nil // corporation jobs are not ingested
	}
	prefs := app.profitPrefsFor(ctx, pool.userID)
	tax, broker := app.industryTradeRates(ctx, pool, now)
	tx, err := app.pool.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx)
	qtx := app.queries.WithTx(tx)
	if err := qtx.DeleteIndustrySummaryForPool(ctx, db.DeleteIndustrySummaryForPoolParams{PoolKind: pool.kind, PoolID: pool.id}); err != nil {
		return err
	}
	if err := qtx.FoldIndustrySummary(ctx, db.FoldIndustrySummaryParams{
		PoolKind: pool.kind, PoolID: pool.id, RegionID: prefs.IndustryRegion, Side: prefs.IndustrySide,
		TaxRate: tax, BrokerRate: broker, FoldedAt: now.UTC(), OwnerKind: pool.ownerKind, OwnerIds: pool.members,
	}); err != nil {
		return fmt.Errorf("summary: %w", err)
	}
	if err := tx.Commit(ctx); err != nil {
		return err
	}
	missing, err := app.queries.ListMissingRecipeKeysForPool(ctx, db.ListMissingRecipeKeysForPoolParams{PoolKind: pool.kind, PoolID: pool.id})
	if err != nil {
		return err
	}
	for _, k := range missing {
		v, err := app.computeRecipeValue(ctx, k.RegionID, k.BlueprintTypeID, k.Me, k.BonusBp, now)
		if err != nil {
			continue
		}
		if err := app.queries.UpsertIndustryRecipeValue(ctx, v); err != nil {
			return err
		}
	}
	return app.queries.ApplyIndustryRecipeValues(ctx, db.ApplyIndustryRecipeValuesParams{PoolKind: pool.kind, PoolID: pool.id})
}

// computeRecipeValue prices one recipe per run at today's stat pack
// in a region: inputs and output on both sides through the house
// order (the engine's prices from our own swept orders, stored
// estimate, labeled fallback), and
// the estimated item value. Per-run quantities are unrounded (the
// game rounds per job, by its runs). A line with no price on a side
// leaves the recipe unpriced and names the type.
func (app *Application) computeRecipeValue(ctx context.Context, regionID, bpID, me int64, bonusBP int32, now time.Time) (db.UpsertIndustryRecipeValueParams, error) {
	bp, err := app.queries.GetSDEBlueprint(ctx, bpID)
	if err != nil {
		return db.UpsertIndustryRecipeValueParams{}, err
	}
	mats, err := app.queries.ListSDEBlueprintMaterials(ctx, bpID)
	if err != nil || len(mats) == 0 {
		return db.UpsertIndustryRecipeValueParams{}, errors.New("no recipe")
	}
	return app.computeRecipeValueWith(ctx, regionID, bp, mats, me, bonusBP, nil, now)
}

func (app *Application) computeRecipeValueWith(ctx context.Context, regionID int64, bp db.SdeBlueprint, mats []db.ListSDEBlueprintMaterialsRow, me int64, bonusBP int32, adjusted map[int64]float64, now time.Time) (db.UpsertIndustryRecipeValueParams, error) {
	v := db.UpsertIndustryRecipeValueParams{
		RegionID:        regionID,
		BlueprintTypeID: bp.BlueprintTypeID,
		Me:              me,
		BonusBp:         bonusBP,
		ComputedAt:      now.UTC(),
		ProductTypeID:   bp.ProductTypeID,
		UnitsPerRun:     max(bp.ProductQuantity, 1),
	}
	ids := make([]int64, 0, len(mats)+1)
	ids = append(ids, bp.ProductTypeID)
	for _, m := range mats {
		ids = append(ids, m.MaterialTypeID)
	}
	itemPrices, err := app.GetItemPrices(ctx, regionID, ids)
	if err != nil {
		return v, err
	}
	if adjusted == nil {
		adjusted = map[int64]float64{}
		if rows, err := app.queries.ListAdjustedPrices(ctx, ids); err == nil {
			for _, r := range rows {
				adjusted[r.TypeID] = r.AdjustedPrice
			}
		}
	}
	v.Priced, v.PricedBuy = true, true
	// Each side prices on its own from unified ItemPrices: an item with no buy
	// leaves the buy figures unpriced and the sell figures standing.
	price := func(typeID int64, mode string) float64 {
		priced, missing, fallback := &v.Priced, &v.MissingTypeID, &v.FallbackUsed
		if mode == module.AppraisalModeBuy {
			priced, missing, fallback = &v.PricedBuy, &v.MissingBuyTypeID, &v.FallbackBuy
		}
		ip, ok := itemPrices[typeID]
		var unit float64
		if ok {
			// Buy side: the engine's Bid at the hub. Sell side: its Ask
			// at the hub, the estimated value where the item has no
			// real market or no ask.
			if mode == module.AppraisalModeBuy {
				if !ip.NoMarket {
					unit = ip.Bid
				}
			} else {
				unit = ip.Ask
				if ip.NoMarket || unit <= 0 {
					unit = ip.Mark
				}
			}
		}
		if unit <= 0 {
			if *priced {
				*priced, *missing = false, typeID
			}
			return 0
		}
		if ip.Source == "outside_fallback" {
			*fallback = true
		}
		return unit
	}
	factor := (1 - float64(min(max(me, 0), 10))/100) * (1 - math.Min(math.Max(float64(bonusBP)/100, 0), 50)/100)
	for _, m := range mats {
		qty := math.Max(1, float64(m.Quantity)*factor)
		v.InputsSell += qty * price(m.MaterialTypeID, module.AppraisalModeSell)
		v.InputsBuy += qty * price(m.MaterialTypeID, module.AppraisalModeBuy)
		v.Eiv += adjusted[m.MaterialTypeID] * float64(m.Quantity)
	}
	units := float64(v.UnitsPerRun)
	v.OutputSell = units * price(bp.ProductTypeID, module.AppraisalModeSell)
	v.OutputBuy = units * price(bp.ProductTypeID, module.AppraisalModeBuy)
	return v, nil
}

// refreshIndustryRecipeValues reprices, after a region's sweep, every
// recipe some summary asks for in that region whose product or materials
// moved (or all recipes on a full sweep), and sets today's figure on
// those summaries. Best-effort: a failure is logged.
func (app *Application) refreshIndustryRecipeValues(ctx context.Context, regionID int64, changed, gone []int64, full bool, now time.Time) {
	keys, err := app.queries.ListIndustryRecipeKeys(ctx, regionID)
	if err != nil {
		logging.Errorf("worker: industry recipe values for %s: %v", marketRegionLabel(regionID), err)
		return
	}
	if len(keys) == 0 {
		return
	}
	if full || len(changed) > 0 || len(gone) > 0 {
		var dirty map[int64]struct{}
		if !full {
			dirty = make(map[int64]struct{}, len(changed)+len(gone))
			for _, id := range changed {
				dirty[id] = struct{}{}
			}
			for _, id := range gone {
				dirty[id] = struct{}{}
			}
		}
		type recipeDef struct {
			bp   db.SdeBlueprint
			mats []db.ListSDEBlueprintMaterialsRow
			ok   bool
		}
		defs := make(map[int64]recipeDef, len(keys))
		loadDef := func(bpID int64) recipeDef {
			if d, seen := defs[bpID]; seen {
				return d
			}
			bp, err := app.queries.GetSDEBlueprint(ctx, bpID)
			if err != nil {
				defs[bpID] = recipeDef{}
				return recipeDef{}
			}
			mats, err := app.queries.ListSDEBlueprintMaterials(ctx, bpID)
			if err != nil || len(mats) == 0 {
				defs[bpID] = recipeDef{}
				return recipeDef{}
			}
			d := recipeDef{bp: bp, mats: mats, ok: true}
			defs[bpID] = d
			return d
		}
		type dueRecipe struct {
			key db.ListIndustryRecipeKeysRow
			def recipeDef
		}
		due := make([]dueRecipe, 0, len(keys))
		matIDSet := map[int64]struct{}{}
		for _, k := range keys {
			d := loadDef(k.BlueprintTypeID)
			if !d.ok {
				continue
			}
			if !full {
				_, hit := dirty[d.bp.ProductTypeID]
				if !hit {
					for _, m := range d.mats {
						if _, ok := dirty[m.MaterialTypeID]; ok {
							hit = true
							break
						}
					}
				}
				if !hit {
					continue
				}
			}
			due = append(due, dueRecipe{key: k, def: d})
			for _, m := range d.mats {
				matIDSet[m.MaterialTypeID] = struct{}{}
			}
		}
		if len(due) > 0 {
			adjusted := make(map[int64]float64, len(matIDSet))
			if len(matIDSet) > 0 {
				allMatIDs := make([]int64, 0, len(matIDSet))
				for id := range matIDSet {
					allMatIDs = append(allMatIDs, id)
				}
				if rows, err := app.queries.ListAdjustedPrices(ctx, allMatIDs); err == nil {
					for _, r := range rows {
						adjusted[r.TypeID] = r.AdjustedPrice
					}
				}
			}
			for _, item := range due {
				v, err := app.computeRecipeValueWith(ctx, regionID, item.def.bp, item.def.mats, item.key.Me, item.key.BonusBp, adjusted, now)
				if err != nil {
					continue
				}
				if err := app.queries.UpsertIndustryRecipeValue(ctx, v); err != nil {
					logging.Errorf("worker: industry recipe value %d: %v", item.key.BlueprintTypeID, err)
					return
				}
			}
		}
	}
	if err := app.queries.ApplyIndustryRecipeValues(ctx, db.ApplyIndustryRecipeValuesParams{RegionID: regionID}); err != nil {
		logging.Errorf("worker: industry today's figures for %s: %v", marketRegionLabel(regionID), err)
	}
}

// inventionRecipe derives an invention job's inputs and output from
// the SDE's invention rows: every attempt takes its datacores, and
// each success makes one T2 blueprint copy of the SDE's runs, so the
// output is copy runs (what a T2 build spends). Its product, a copy,
// has no market price: the job never stands as stock.
func (app *Application) inventionRecipe(ctx context.Context, j esi.IndustryJob) ([]jobMaterial, int64, error) {
	recipe, ok, err := app.deliveredJobRecipe(ctx, j)
	if err != nil {
		return nil, 0, err
	}
	if !ok {
		return nil, 0, pgx.ErrNoRows
	}
	mats, units := recipe.materials(j, 0, 0)
	return mats, units, nil
}

// landContractSales stores the lines of the character's completed item
// exchange contracts it issued (not for its corporation) that it sold
// items on: each included item leaves the pool's stock when the
// contract completed. ESI prices a contract whole, so its price is
// split across the lines by their house value, or by quantity when no
// line has one. It returns the types they move and the earliest
// completion among the new ones.
func (app *Application) landContractSales(ctx context.Context, src ledgerSource) ([]int64, time.Time, error) {
	if src.kind != ownerChar {
		return nil, time.Time{}, nil
	}
	var contracts esi.Contracts
	if json.Unmarshal([]byte(src.contracts.Payload), &contracts) != nil {
		return nil, time.Time{}, nil
	}
	type sale struct {
		c  esi.Contract
		at time.Time
	}
	var sales []sale
	ids := make([]int64, 0, len(contracts))
	for _, c := range contracts {
		if c.Type != "item_exchange" || c.Status != "finished" || c.IssuerID != src.ownerID || c.ForCorporation || c.Price <= 0 {
			continue
		}
		at, err := time.Parse(time.RFC3339, c.DateCompleted)
		if err != nil {
			continue
		}
		sales = append(sales, sale{c, at})
		ids = append(ids, c.ContractID)
	}
	if len(sales) == 0 {
		return nil, time.Time{}, nil
	}
	payloads, err := app.contractDetailPayloads(ctx, ids)
	if err != nil {
		return nil, time.Time{}, err
	}
	priceOf := app.lazyHouseValueOf(ctx)
	touched := map[int64]bool{}
	var earliest time.Time
	for _, s := range sales {
		c, at := s.c, s.at
		payload, ok := payloads[c.ContractID]
		if !ok {
			continue // its items have not been fetched yet
		}
		var items []esi.ContractItem
		if json.Unmarshal([]byte(payload), &items) != nil {
			continue
		}
		qty := map[int64]int64{}
		for _, it := range items {
			if it.IsIncluded && it.Quantity > 0 {
				qty[it.TypeID] += it.Quantity
			}
		}
		if len(qty) == 0 {
			continue
		}
		p := db.InsertLedgerContractItemsBatchParams{OwnerKind: src.kind, OwnerID: src.ownerID, ContractID: c.ContractID, At: at, SplitBy: "value"}
		value, units := 0.0, int64(0)
		weight := map[int64]float64{}
		for t, n := range qty {
			if price, ok := priceOf(t); ok {
				weight[t] = price * float64(n)
				value += weight[t]
			}
			units += n
		}
		if value <= 0 {
			p.SplitBy = "quantity"
		}
		for t, n := range qty {
			share := float64(n) / float64(units)
			if value > 0 {
				share = weight[t] / value
			}
			p.TypeIds = append(p.TypeIds, t)
			p.Quantities = append(p.Quantities, n)
			p.PriceShares = append(p.PriceShares, c.Price*share)
		}
		rows, err := app.queries.InsertLedgerContractItemsBatch(ctx, p)
		if err != nil {
			return nil, time.Time{}, err
		}
		for _, t := range rows {
			touched[t] = true
		}
		if len(rows) > 0 && (earliest.IsZero() || at.Before(earliest)) {
			earliest = at
		}
	}
	types := make([]int64, 0, len(touched))
	for t := range touched {
		types = append(types, t)
	}
	return types, earliest, nil
}

// contractDetailPayloads reads the stored item lists of some
// contracts in one query, keyed by contract id. A contract whose
// items are not fetched yet is absent.
func (app *Application) contractDetailPayloads(ctx context.Context, ids []int64) (map[int64]string, error) {
	out := make(map[int64]string, len(ids))
	if len(ids) == 0 {
		return out, nil
	}
	rows, err := app.queries.ListContractDetailPayloadsForContracts(ctx, ids)
	if err != nil {
		return nil, err
	}
	for _, r := range rows {
		out[r.ContractID] = r.Payload
	}
	return out, nil
}
