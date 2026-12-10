package fitview

import (
	"context"
	"encoding/json"
	"fmt"
	"math"

	"evesynapse/internal/fit"
)

// The tank chart's simulation: the longest it runs, and how many
// slices the chart's time axis takes.
const (
	fitTankHorizon = 1800.0
	fitTankSamples = 240
)

// FitTankLayer is one layer of the ship under fire: its hit points,
// its effective hit points against the damage mix, what repairs it a
// second at best (shield: the recharge's peak plus boosters, every
// repairer cycling, fleet repairs included) in hit points and in
// effective hit points, the part of that the fleet's remote repairers
// give (Remote, effective hit points a second), what the repairers
// keep up over a long fight on the capacitor (Held, effective hit
// points a second), and when it broke (0: it held).
type FitTankLayer struct {
	Key     string  `json:"key"`
	Label   string  `json:"label"`
	HP      float64 `json:"hp"`
	EHP     float64 `json:"ehp"`
	Rep     float64 `json:"rep"`
	Tank    float64 `json:"tank"`
	Remote  float64 `json:"remote"`
	Held    float64 `json:"held"`
	BrokeAt float64 `json:"brokeAt"`
}

// FitTankData is the tank-under-fire chart's data: the damage mix (in
// percent) and where it came from, the incoming damage per second,
// the time axis, each layer and the lowest effective hit points it
// has left in each slice, the capacitor's lowest percent in each
// slice (nil when no repairer uses capacitor) and when a repairer
// first found too little to start (0: never), and when the hull broke
// (0: the tank holds, and Settle is the lowest it dips to in the end,
// in percent of the full figure).
type FitTankData struct {
	Source   string         `json:"source"`
	Name     string         `json:"name,omitempty"`
	Mix      fit.DamageMix  `json:"mix"`
	DPS      float64        `json:"dps"`
	OwnDPS   float64        `json:"ownDps"`
	End      float64        `json:"end"`
	T        []float64      `json:"t"`
	Layers   []FitTankLayer `json:"layers"`
	Left     [][]float64    `json:"left"`
	Cap      []float64      `json:"cap,omitempty"`
	CapDryAt float64        `json:"capDryAt"`
	BreakAt  float64        `json:"breakAt"`
	Settle   float64        `json:"settle"`
}

// FitTankInput is what the tank chart is asked for: the damage
// source (omni, ammo, fit or custom), the ammo type, the attacking fit
// and its name, a custom mix, and the incoming damage per second (0:
// the attacking fit's own, or this fit's own).
type FitTankInput struct {
	Source  string
	Ammo    int64
	Fit     *FitDoc
	FitName string
	Mix     fit.DamageMix
	DPS     float64
}

// fitOmni is an even mix of all four damage types.
var fitOmni = fit.DamageMix{EM: 1, Thermal: 1, Kinetic: 1, Explosive: 1}

// FitTank simulates the fit under a steady stream of damage of the
// given mix (any scale) at dps raw damage a second. Damage takes the
// shield, then the armor, then the hull; the shield's own recharge
// (peaking at a quarter full) works on the shield. Fleet effects act
// as they would in the fight: remote repairers cycle from the start,
// each repair landing as its cycle ends, and neutralizers and
// transmitters drain or fill the capacitor. The repairers run
// on the capacitor alongside every other cycling module, as the cap
// chart flies them: each starts a cycle once its layer is missing a
// cycle's repair and the capacitor holds what the cycle needs, a shield booster's repair
// lands as the cycle starts and an armor or hull repairer's as it
// ends, and an ancillary repairer pauses to reload. Nil for a ship
// without hit points.
func FitTank(res *fit.Result, mix fit.DamageMix, dps float64) *FitTankData {
	if res == nil || res.ShieldHP+res.ArmorHP+res.HullHP <= 0 {
		return nil
	}
	sum := mix.Total()
	if sum <= 0 {
		mix, sum = fitOmni, 4
	}
	w := [4]float64{mix.EM / sum, mix.Thermal / sum, mix.Kinetic / sum, mix.Explosive / sum}
	data := &FitTankData{Source: "omni", DPS: math.Max(dps, 0), OwnDPS: math.Round(res.DPS),
		Mix: fit.DamageMix{EM: round1(w[0] * 100), Thermal: round1(w[1] * 100), Kinetic: round1(w[2] * 100), Explosive: round1(w[3] * 100)}}

	// k is the share of raw damage a layer loses as hit points: the
	// mix weighted by the layer's resonances (HP over EHP per type).
	share := func(hp float64, p fit.EHPProfile) float64 {
		if hp <= 0 {
			return 1
		}
		k := 0.0
		for i, ehp := range [4]float64{p.EM, p.Thermal, p.Kinetic, p.Explosive} {
			if ehp > 0 {
				k += w[i] * hp / ehp
			}
		}
		return math.Max(k, 1e-9)
	}
	full := [3]float64{res.ShieldHP, res.ArmorHP, res.HullHP}
	k := [3]float64{share(res.ShieldHP, res.ShieldEHP), share(res.ArmorHP, res.ArmorEHP), share(res.HullHP, res.HullEHP)}
	remote := [3]float64{res.IncomingShieldRate, res.IncomingArmorRate, res.IncomingHullRate}
	rep := [3]float64{res.ShieldBoostRate + remote[0], res.ArmorRepairRate + remote[1], res.HullRepairRate + remote[2]}
	labels := [3][2]string{{"shield", "Shield"}, {"armor", "Armor"}, {"hull", "Hull"}}
	held := fitTankSim(res, k, full, 0, fitTankHorizon, true).held
	for i := range full {
		best, kept := rep[i], held[i]
		if i == 0 {
			best += res.ShieldRegenPeak
			kept += res.ShieldRegenPeak
		}
		// The run's steps can land a cycle a step early; what is kept
		// never beats the best.
		kept = math.Min(kept, best)
		data.Layers = append(data.Layers, FitTankLayer{Key: labels[i][0], Label: labels[i][1], HP: math.Round(full[i]),
			EHP: math.Round(full[i] / k[i]), Rep: round1(best), Tank: round1(best / k[i]), Remote: round1(remote[i] / k[i]), Held: round1(kept / k[i])})
	}

	run := fitTankSim(res, k, full, data.DPS, fitTankHorizon, false)
	for i := range full {
		data.Layers[i].BrokeAt = round1(run.brokeAt[i])
	}
	data.BreakAt, data.CapDryAt = round1(run.breakAt), round1(run.dryAt)

	// The axis: to the break, or past the point where the tank and
	// the capacitor have settled, each staying from then on inside the
	// band it swings through over the run's last quarter.
	ehpOf := func(l [3]float64) float64 { return l[0]/k[0] + l[1]/k[1] + l[2]/k[2] }
	if data.BreakAt > 0 {
		data.End = data.BreakAt
	} else {
		total := ehpOf(full)
		ehp := make([]float64, len(run.hp))
		for n, l := range run.hp {
			ehp[n] = ehpOf(l)
		}
		settled := func(v []float64, tol float64) float64 {
			lo, hi := math.Inf(1), math.Inf(-1)
			for _, x := range v[len(v)*3/4:] {
				lo, hi = math.Min(lo, x), math.Max(hi, x)
			}
			for n := len(v) - 1; n >= 0; n-- {
				if v[n] < lo-tol || v[n] > hi+tol {
					return float64(n+1) * run.dt
				}
			}
			return 0
		}
		settle := settled(ehp, 0.01*total)
		if run.cap != nil {
			settle = math.Max(settle, settled(run.cap, 0.02))
		}
		final := math.Inf(1)
		for _, x := range ehp[len(ehp)*3/4:] {
			final = math.Min(final, x)
		}
		data.End = math.Min(math.Max(settle*1.25, math.Max(30, data.CapDryAt*1.2)), fitTankHorizon)
		data.Settle = round1(final / total * 100)
	}

	// Each slice keeps the lowest level inside it, so a repairer's
	// sawtooth draws as its low edge, the closest the tank came.
	data.Left = make([][]float64, 3)
	withCap := run.cap != nil
	for i := 0; i <= fitTankSamples; i++ {
		t := data.End * float64(i) / fitTankSamples
		hi := min(int(math.Round(t/run.dt)), len(run.hp)-1)
		lo := hi
		if i > 0 {
			lo = min(int(math.Round(data.End*float64(i-1)/fitTankSamples/run.dt))+1, hi)
		}
		low, capLow := [3]float64{math.Inf(1), math.Inf(1), math.Inf(1)}, math.Inf(1)
		for n := lo; n <= hi; n++ {
			for l := range low {
				low[l] = math.Min(low[l], run.hp[n][l])
			}
			if withCap {
				capLow = math.Min(capLow, run.cap[n])
			}
		}
		data.T = append(data.T, round1(t))
		for l := range low {
			data.Left[l] = append(data.Left[l], math.Round(low[l]/k[l]))
		}
		if withCap {
			data.Cap = append(data.Cap, round1(capLow*100))
		}
	}
	return data
}

// fitTankRun is one run of the tank simulation: its step, each
// layer's hit points and the capacitor's share of full after every
// step (cap nil when no repairer uses capacitor), when each layer and
// the hull broke, when a repairer first found too little capacitor,
// and in a sustained run what each layer's repairers restored a
// second over the run's second half.
type fitTankRun struct {
	dt      float64
	hp      [][3]float64
	cap     []float64
	brokeAt [3]float64
	breakAt float64
	dryAt   float64
	held    [3]float64
}

// fitTankSim steps the fit from full under dps raw damage a second
// of a mix that costs each layer k hit points a point, until the hull
// breaks or end. A sustained run keeps every repairer busy as if its
// layer were always damaged and takes no damage, to measure what the
// capacitor keeps the repairers running at.
func fitTankSim(res *fit.Result, k, full [3]float64, dps, end float64, sustained bool) fitTankRun {
	cycles := res.CapCycles
	capMax, tau := res.CapacitorCapacity, res.CapacitorRechargeSecs
	hasCap := capMax > 0 && tau > 0
	capRepair := false
	dt := 0.1
	for _, c := range cycles {
		dt = math.Min(dt, c.Cycle/20)
		capRepair = capRepair || (c.Repair > 0 && c.Need > 0)
	}
	run := fitTankRun{dt: math.Max(dt, 0.02)}
	dt = run.dt
	decay := 1.0
	if hasCap {
		decay = math.Exp(-5 * dt / tau)
	}
	steps := int(end / dt)
	if !sustained {
		run.hp = make([][3]float64, 0, steps+1)
		if hasCap && capRepair {
			run.cap = make([]float64, 0, steps+1)
		}
	}
	next := make([]float64, len(cycles))
	used := make([]int, len(cycles))
	due := make([]float64, len(cycles)) // when a started armor or hull cycle lands
	left, level := full, capMax
	var restored [3]float64
	tail := end / 2
	land := func(t float64, c fit.CapCycle) {
		l := int(c.Layer) - 1
		left[l] = math.Min(full[l], left[l]+c.Repair)
		if sustained && t >= tail {
			restored[l] += c.Repair
		}
	}
	for n := 0; n <= steps; n++ {
		t := float64(n) * dt
		for i, c := range cycles {
			if due[i] > 0 && t+1e-9 >= due[i] {
				due[i] = 0
				land(t, c)
			}
		}
		// Capacitor boosters first: a module starting in the same
		// instant sees the injected capacitor.
		for pass := 0; pass < 2; pass++ {
			for i, c := range cycles {
				if (pass == 0) != (c.Inject > 0) || t+1e-9 < next[i] {
					continue
				}
				// A fleet mate's remote repairer cycles on its own
				// capacitor from the start, its repair landing as each
				// cycle ends.
				if c.Remote {
					if c.Repair > 0 {
						due[i] = t + c.Cycle
					}
					next[i] += c.Cycle
					continue
				}
				// Another ship's neutralizer or transmitter cycles on
				// its own capacitor: it never waits for this one.
				if c.Drain > 0 || c.Transfer > 0 {
					if hasCap {
						level = math.Max(0, math.Min(capMax, level-c.Drain+c.Transfer))
					}
					next[i] += c.Cycle
					continue
				}
				// A pilot starts a repairer once its layer is missing a
				// cycle's repair (half the layer at most), not on the
				// first point of damage, so no cycle is wasted on a
				// layer it would overfill.
				if l := c.Layer - 1; c.Repair > 0 && !sustained && full[l]-left[l] < math.Min(c.Repair, full[l]/2) {
					next[i] = t + dt
					continue
				}
				if hasCap && c.Inject > 0 && level+c.Inject-c.Need > capMax {
					next[i] = t + dt
					continue
				}
				if hasCap && c.Need > level {
					if c.Repair > 0 && run.dryAt == 0 {
						run.dryAt = math.Max(t, dt)
					}
					next[i] = t + dt
					continue
				}
				if hasCap {
					level = math.Min(capMax, level-c.Need+c.Inject)
				}
				next[i] += c.Cycle
				used[i]++
				if c.Clip > 0 && used[i] >= c.Clip {
					next[i] += c.Reload
					used[i] = 0
				}
				switch {
				case c.Repair <= 0:
				case c.Layer == fit.RepairShield:
					land(t, c)
				default:
					due[i] = t + c.Cycle
				}
			}
		}
		if hasCap {
			root := 1 + (math.Sqrt(level/capMax)-1)*decay
			level = capMax * root * root
		}
		if sustained {
			continue
		}
		if full[0] > 0 {
			x := left[0] / full[0]
			left[0] = math.Min(full[0], left[0]+4*res.ShieldRegenPeak*(math.Sqrt(x)-x)*dt)
		}
		raw := dps * dt
		for i := 0; i < 3 && raw > 0; i++ {
			if loss := raw * k[i]; loss < left[i] {
				left[i] -= loss
				raw = 0
			} else {
				raw -= left[i] / k[i]
				left[i] = 0
				if run.brokeAt[i] == 0 && full[i] > 0 {
					run.brokeAt[i] = math.Max(t, dt)
				}
			}
		}
		run.hp = append(run.hp, left)
		if run.cap != nil {
			run.cap = append(run.cap, level/capMax)
		}
		if left[2] <= 0 && full[2] > 0 {
			run.breakAt = math.Max(t, dt)
			break
		}
	}
	for l := range restored {
		run.held[l] = restored[l] / (end - tail)
	}
	return run
}

// fitTankDefaultDPS is the incoming damage the chart starts from: the
// fit's own damage per second, as if it met itself, or 500.
func fitTankDefaultDPS(res *fit.Result) float64 {
	if res != nil && res.DPS >= 1 {
		return math.Round(res.DPS)
	}
	return 500
}

// FitTankJSON is the chart's starting data for the stats block: an
// even mix at the fit's own damage per second.
func FitTankJSON(res *fit.Result) string {
	data := FitTank(res, fitOmni, fitTankDefaultDPS(res))
	if data == nil {
		return ""
	}
	b, err := json.Marshal(data)
	if err != nil {
		return ""
	}
	return string(b)
}

// FitTankCustom simulates the posted fit under the damage in in: an
// even mix, an ammo type's mix, another fit's damage (with all skills
// at V, its own damage per second unless one is given) or a custom
// mix. The string is why it could not, for the visitor.
func (app *Builder) FitTankCustom(ctx context.Context, doc *FitDoc, pilotID, cloneID int64, in FitTankInput) (*FitTankData, string) {
	if doc.ShipTypeID <= 0 {
		return nil, "Pick a ship first."
	}
	run, _ := app.LoadFitRun(ctx, doc, pilotID, cloneID)
	if run.Snap == nil {
		return nil, "That fit couldn't be simulated."
	}
	res := run.Compute(doc, doc.Charges)
	mix, dps, name := fitOmni, in.DPS, ""
	switch in.Source {
	case "custom":
		mix = in.Mix
		if mix.Total() <= 0 {
			return nil, "Give at least one damage type a share."
		}
	case "ammo":
		snap, err := fit.LoadSnapshot(ctx, app.queries, []int64{in.Ammo})
		if err != nil || snap == nil {
			return nil, "That ammunition couldn't be read."
		}
		a := snap.Attrs[in.Ammo]
		mix = fit.DamageMix{EM: a[fit.AttrDamageEM], Thermal: a[fit.AttrDamageThermal], Kinetic: a[fit.AttrDamageKinetic], Explosive: a[fit.AttrDamageExplosive]}
		if mix.Total() <= 0 {
			return nil, "That charge does no damage."
		}
		name = app.env.CachedTypeNames(ctx, []int64{in.Ammo})[in.Ammo]
	case "fit":
		if in.Fit == nil || in.Fit.ShipTypeID <= 0 {
			return nil, "That fit couldn't be found."
		}
		other, _ := app.LoadFitRun(ctx, in.Fit, 0, 0)
		if other.Snap == nil {
			return nil, "That fit couldn't be simulated."
		}
		ores := other.Compute(in.Fit, in.Fit.Charges)
		mix = ores.DPSByType
		if mix.Total() <= 0 {
			return nil, "That fit does no damage."
		}
		if dps <= 0 {
			dps = math.Round(ores.DPS)
		}
		name = in.FitName
	default:
		in.Source = "omni"
	}
	if dps <= 0 {
		dps = fitTankDefaultDPS(res)
	}
	data := FitTank(res, mix, dps)
	if data == nil {
		return nil, "That ship has no hit points to chart."
	}
	data.Source, data.Name = in.Source, name
	if name == "" && in.Source == "ammo" {
		data.Name = fmt.Sprintf("Type #%d", in.Ammo)
	}
	return data, ""
}
