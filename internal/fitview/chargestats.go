package fitview

import (
	"context"
	"maps"

	"evesynapse/internal/fit"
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
	Kind  string `json:"kind"` // the glyph and colour (FitGlyphKind)
}

// FitChargeStats answers what each charge the weapon type takes does
// in the fit. The engine runs once per charge, with the charge in
// every module of the type the way the drawer's pick loads it, and
// the weapon's groups give the figures (FitChargeFigs). A weapon the
// fit does not hold lists its charges without figures.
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
	for i := range doc.Items {
		if doc.Items[i].TypeID == weaponID {
			doc.Items[i].Charges = nil // one charge for every module
		}
	}
	run, _ := app.LoadFitRun(ctx, doc, pilotID, cloneID, ids...)
	if run.Snap == nil {
		return out
	}
	charges := make(map[int64]int64, len(doc.Charges)+1)
	maps.Copy(charges, doc.Charges)
	for i := range out {
		charges[weaponID] = out[i].ID
		out[i].Figs = FitChargeFigs(run.Compute(doc, charges), weaponID)
	}
	return out
}

// FitChargeFigs reads a weapon type's figures off a result: the DPS
// of every module of the type (all that load the charge), its reach (a turret's optimal plus falloff, a
// missile's flight range) and what its hits depend on (a turret's
// tracking, a missile's explosion radius). Nil when the type deals
// no damage in the fit (offline, or no charge loaded).
func FitChargeFigs(res *fit.Result, weaponID int64) []FitChargeFig {
	var dps float64
	var w *fit.WeaponReach
	for i := range res.Weapons {
		if res.Weapons[i].TypeID != weaponID {
			continue
		}
		dps += res.Weapons[i].DPS
		if w == nil {
			w = &res.Weapons[i]
		}
	}
	if w == nil {
		return nil
	}
	fig := func(label, glyph, value string) FitChargeFig {
		return FitChargeFig{Label: label, Value: value, Kind: FitGlyphKind(glyph)}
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
