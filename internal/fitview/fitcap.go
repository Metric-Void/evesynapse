package fitview

import (
	"encoding/json"
	"math"

	"evesynapse/internal/fit"
)

// fitCapSamples is how many slices the capacitor chart's time axis
// takes. Each slice keeps the lowest and highest level inside it, so
// the sawtooth of modules cycling draws as a band at any zoom.
const fitCapSamples = 240

// FitCapData is the capacitor chart's data: the time axis (the end
// of each slice, seconds), the capacity and peak recharge, and one run
// per way of flying the fit. The first run uses the capacitor boosters
// when any are fitted; a second runs on recharge alone.
type FitCapData struct {
	End      float64     `json:"end"`
	T        []float64   `json:"t"`
	Capacity float64     `json:"capacity"`
	Peak     float64     `json:"peak"`
	Runs     []FitCapRun `json:"runs"`
}

// FitCapRun is the capacitor's level over time, flown one way: the
// lowest and highest percent in each slice, whether every module kept
// cycling, the level it settles around, and when a module first found
// too little capacitor to start (0 when none did).
type FitCapRun struct {
	Key    string    `json:"key"`
	Label  string    `json:"label"`
	Lo     []float64 `json:"lo"`
	Hi     []float64 `json:"hi"`
	Stable bool      `json:"stable"`
	Settle float64   `json:"settle"`
	DryAt  float64   `json:"dryAt"`
	Lowest float64   `json:"lowest"`
}

// FitCap simulates the capacitor and returns the chart's data and its
// JSON; both are empty for a ship without a capacitor. With nothing
// that uses or injects capacitor, the one run is the recharge from
// empty over the ship's recharge time.
func FitCap(res *fit.Result) (*FitCapData, string) {
	if res == nil || res.CapacitorCapacity <= 0 || res.CapacitorRechargeSecs <= 0 {
		return nil, ""
	}
	// Repairers that run on charges alone use no capacitor.
	cycles := make([]fit.CapCycle, 0, len(res.CapCycles))
	for _, c := range res.CapCycles {
		if c.Need > 0 || c.Inject > 0 || c.Drain > 0 || c.Transfer > 0 {
			cycles = append(cycles, c)
		}
	}
	if len(cycles) == 0 {
		end := math.Min(math.Max(res.CapacitorRechargeSecs, 60), 1800)
		data := &FitCapData{End: end, Capacity: res.CapacitorCapacity, Peak: res.CapacitorPeakRecharge}
		for i := 1; i <= fitCapSamples; i++ {
			data.T = append(data.T, round1(end*float64(i)/fitCapSamples))
		}
		data.Runs = []FitCapRun{fitCapRunFrom("recharge", "Recharge from empty", res, nil, end, 0)}
		b, err := json.Marshal(data)
		if err != nil {
			return nil, ""
		}
		return data, string(b)
	}
	boosted := false
	passive := make([]fit.CapCycle, 0, len(cycles))
	for _, c := range cycles {
		if c.Inject > 0 {
			boosted = true
			continue
		}
		passive = append(passive, c)
	}
	// Other ships' neutralizers and transfers act on both runs.
	outside := res.CapDrainRate - res.CapTransferRate
	end := fitCapHorizon(res, res.CapacitorDraw+outside)
	if boosted {
		end = math.Max(end, fitCapHorizon(res, res.CapacitorDraw-res.CapacitorInjection+outside))
	}
	data := &FitCapData{End: end, Capacity: res.CapacitorCapacity, Peak: res.CapacitorPeakRecharge}
	for i := 1; i <= fitCapSamples; i++ {
		data.T = append(data.T, round1(end*float64(i)/fitCapSamples))
	}
	if boosted {
		data.Runs = append(data.Runs, fitCapRun("boost", "With capacitor boosters", res, cycles, end))
	}
	data.Runs = append(data.Runs, fitCapRun("passive", "Recharge alone", res, passive, end))
	b, err := json.Marshal(data)
	if err != nil {
		return nil, ""
	}
	return data, string(b)
}

// fitCapHorizon is how long the chart runs for a net draw: past the
// moment it empties, or one full recharge time when it holds, so the
// level has settled; never under a minute or over half an hour.
func fitCapHorizon(res *fit.Result, net float64) float64 {
	end := res.CapacitorRechargeSecs
	if net > res.CapacitorPeakRecharge {
		k := 10 * res.CapacitorCapacity / res.CapacitorRechargeSecs
		// Draining from full at no less than net minus the peak
		// recharge empties no later than this.
		end = res.CapacitorCapacity / math.Max(net-res.CapacitorPeakRecharge, k*0.01) * 1.3
	}
	return math.Min(math.Max(end, 60), 1800)
}

// fitCapRun steps the capacitor from full: the recharge curve between
// steps is solved exactly (the root of the level moves toward full by
// e^(-5 dt / recharge time)), every module starts its first cycle at
// once, a booster injects at a cycle start once its charge fits under
// full and pauses to reload after a clip, and a module that finds too
// little capacitor waits until there is enough.
func fitCapRun(key, label string, res *fit.Result, cycles []fit.CapCycle, end float64) FitCapRun {
	return fitCapRunFrom(key, label, res, cycles, end, 1)
}

// fitCapRunFrom is fitCapRun from a starting level (a share of full).
func fitCapRunFrom(key, label string, res *fit.Result, cycles []fit.CapCycle, end, start float64) FitCapRun {
	capMax := res.CapacitorCapacity
	tau := res.CapacitorRechargeSecs
	dt := 0.1
	for _, c := range cycles {
		dt = math.Min(dt, c.Cycle/20)
	}
	dt = math.Max(dt, 0.01)
	next := make([]float64, len(cycles))
	used := make([]int, len(cycles))
	run := FitCapRun{Key: key, Label: label, Lo: make([]float64, fitCapSamples), Hi: make([]float64, fitCapSamples), Lowest: 100}
	for i := range run.Lo {
		run.Lo[i], run.Hi[i] = 100, 0
	}
	level := capMax * start
	decay := math.Exp(-5 * dt / tau)
	settleFrom := end * 0.8
	settleSum, settleN := 0.0, 0
	for t := 0.0; t <= end; t += dt {
		slot := int(t / end * fitCapSamples)
		if slot >= fitCapSamples {
			slot = fitCapSamples - 1
		}
		// The level just before this instant's activations is the
		// top of a sawtooth tooth.
		run.Hi[slot] = math.Max(run.Hi[slot], level/capMax*100)
		// Boosters first: a module starting in the same instant sees
		// the injected capacitor.
		for pass := 0; pass < 2; pass++ {
			for i, c := range cycles {
				if (pass == 0) != (c.Inject > 0) || t+1e-9 < next[i] {
					continue
				}
				// Another ship's neutralizer or transmitter cycles on
				// its own capacitor: it never waits for this one.
				if c.Drain > 0 || c.Transfer > 0 {
					level = math.Max(0, math.Min(capMax, level-c.Drain+c.Transfer))
					next[i] += c.Cycle
					continue
				}
				// A booster holds its charge until it fits rather than
				// spilling it over a full capacitor, as a pilot flies it.
				if c.Inject > 0 && level+c.Inject-c.Need > capMax {
					next[i] = t + dt
					continue
				}
				if c.Need > level {
					if run.DryAt == 0 {
						run.DryAt = round1(math.Max(t, dt))
					}
					next[i] = t + dt
					continue
				}
				level = math.Min(capMax, level-c.Need+c.Inject)
				next[i] += c.Cycle
				used[i]++
				if c.Clip > 0 && used[i] >= c.Clip {
					next[i] += c.Reload
					used[i] = 0
				}
			}
		}
		pct := level / capMax * 100
		run.Lo[slot] = math.Min(run.Lo[slot], pct)
		run.Hi[slot] = math.Max(run.Hi[slot], pct)
		run.Lowest = math.Min(run.Lowest, pct)
		if t >= settleFrom {
			settleSum += pct
			settleN++
		}
		root := math.Sqrt(level / capMax)
		root = 1 + (root-1)*decay
		level = capMax * root * root
	}
	for i := range run.Lo {
		run.Lo[i], run.Hi[i] = round1(run.Lo[i]), round1(run.Hi[i])
	}
	run.Lowest = round1(run.Lowest)
	run.Stable = run.DryAt == 0
	if run.Stable && settleN > 0 {
		run.Settle = round1(settleSum / float64(settleN))
	}
	return run
}
