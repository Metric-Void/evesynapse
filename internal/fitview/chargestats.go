package fitview

import (
	"context"
	"maps"

	"evesynapse/internal/fit"
	"evesynapse/internal/itemsheet"
)

// FitChargeStat is one charge a weapon takes, with what it does in
// the fitted weapon: a row of the charge drawer.
type FitChargeStat struct {
	ID   int64          `json:"id"`
	Name string         `json:"name"`
	Figs []FitChargeFig `json:"figs,omitempty"`
}

// FitChargeFig is one figure of a charge drawer row, shown as its
// glyph and value; the label names it.
type FitChargeFig struct {
	Label string `json:"label"`
	Value string `json:"value"`
	Kind  string `json:"kind"` // the glyph and colour (itemsheet.KindForLabel)
}

// FitChargeStats answers what each charge the weapon type takes does
// in the fit. A pick loads the charge into every fitted weapon that
// takes it, each module of them, so the engine runs once per charge
// with it loaded so, and the figures (FitChargeFigs) count all those
// weapons' damage. A weapon the fit does not hold lists its charges
// without figures.
func (app *Builder) FitChargeStats(ctx context.Context, doc *FitDoc, pilotID, cloneID, weaponID int64) []FitChargeStat {
	cands := app.FitChargeCandidates(ctx, weaponID)
	out := make([]FitChargeStat, 0, len(cands))
	if len(cands) == 0 {
		return out
	}
	ids := make([]int64, 0, len(cands))
	for _, c := range cands {
		ids = append(ids, c.TypeID)
		out = append(out, FitChargeStat{ID: c.TypeID, Name: c.Name})
	}
	run, _ := app.LoadFitRun(ctx, doc, pilotID, cloneID, ids...)
	if run.Snap == nil {
		return out
	}
	// The fit's other weapon types and the charges each takes (one
	// candidate read per type; a fit holds a few).
	takes := map[int64]map[int64]bool{}
	for _, it := range doc.Items {
		if it.Cargo || it.TypeID == weaponID || takes[it.TypeID] != nil || !FitTakesCharges(run.Snap, it.TypeID) {
			continue
		}
		set := map[int64]bool{}
		for _, row := range app.FitChargeCandidates(ctx, it.TypeID) {
			set[row.TypeID] = true
		}
		takes[it.TypeID] = set
	}
	for i := range out {
		c := out[i].ID
		weapons := map[int64]bool{weaponID: true}
		for w, set := range takes {
			if set[c] {
				weapons[w] = true
			}
		}
		charges := make(map[int64]int64, len(doc.Charges)+len(weapons))
		maps.Copy(charges, doc.Charges)
		for w := range weapons {
			charges[w] = c
		}
		res := run.ComputeItems(doc, oneCharge(run.Items, weapons), charges)
		out[i].Figs = FitChargeFigs(res, weaponID, weapons)
	}
	return out
}

// oneCharge folds the engine inputs of the given weapon types into one
// per state with no charge of their own, so the type's charge loads
// in every module, the way a pick clears each module's own.
func oneCharge(items []fit.ItemInput, weapons map[int64]bool) []fit.ItemInput {
	type key struct {
		typeID int64
		state  string
	}
	out := make([]fit.ItemInput, 0, len(items))
	at := map[key]int{}
	for _, in := range items {
		if !weapons[in.TypeID] {
			out = append(out, in)
			continue
		}
		k := key{in.TypeID, in.State}
		if i, ok := at[k]; ok {
			out[i].Quantity += in.Quantity
			continue
		}
		in.Charge = 0
		at[k] = len(out)
		out = append(out, in)
	}
	return out
}

// FitChargeFigs reads a charge's figures off a result: the DPS of
// every module of the weapons loading it, then the reach (a turret's
// optimal plus falloff, a missile's flight range) and what its hits
// depend on (a turret's tracking, a missile's explosion radius) of
// the weapon it was picked for. Nil when that weapon deals no damage
// in the fit (offline, or no charge loaded).
func FitChargeFigs(res *fit.Result, weaponID int64, weapons map[int64]bool) []FitChargeFig {
	var dps float64
	var w *fit.WeaponReach
	for i := range res.Weapons {
		if !weapons[res.Weapons[i].TypeID] {
			continue
		}
		dps += res.Weapons[i].DPS
		if w == nil && res.Weapons[i].TypeID == weaponID {
			w = &res.Weapons[i]
		}
	}
	if w == nil {
		return nil
	}
	fig := func(label, glyph, value string) FitChargeFig {
		return FitChargeFig{Label: label, Value: value, Kind: itemsheet.KindForLabel(glyph)}
	}
	km := func(m float64) string { return FitVisualNum(m/1000) + " km" }
	if w.Kind == fit.ReachBreacher {
		dps = w.DPS // a cap per target, however many launchers
	}
	figs := []FitChargeFig{fig("DPS", "DPS", FitFmt1(dps))}
	switch w.Kind {
	case fit.ReachTurret:
		figs = append(figs,
			fig("Optimal + falloff", "Optimal", km(w.Optimal+w.Falloff)),
			fig("Tracking", "Tracking", FitTipNum3(w.Tracking)))
	case fit.ReachArea:
		figs = append(figs,
			fig("Optimal + falloff", "Optimal", km(w.Optimal+w.Falloff)),
			fig("Explosion radius", "Signature", FitFmt0(w.ExplosionRadius)+" m"))
	case fit.ReachMissile:
		figs = append(figs,
			fig("Flight range", "Optimal", km(w.Range)),
			fig("Explosion radius", "Signature", FitFmt0(w.ExplosionRadius)+" m"))
	case fit.ReachBreacher:
		figs = append(figs, fig("Flight range", "Optimal", km(w.Range)))
	}
	return figs
}
