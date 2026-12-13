package reprowatcher

// calc.go is the pure comparison. Every figure is per one unit of the
// input item, so rows read against that item's raw unit prices: the
// yield floors each material over a lot of whole reprocessed portions
// (the smallest lot of at least 1,000 units, matching the reference
// tool's sample), outputs are valued at their chosen-side Jita 4-4
// quote, the in-game reprocessing tax percentage rides on the ESI
// adjusted prices as the CEVE Industry calculator does, and the courier
// charge is a volume rate per m³ plus a set percent of the input's
// Jita 4-4 highest buy. Nothing here touches the database or the
// request; the run feeds it stored quotes and it returns the figures.

import (
	"math"
	"sort"
)

const (
	// minLot is the reference sample size; the lot is rounded up to a
	// whole number of portions so nothing is left unrefined.
	minLot = 1000
	// gasRefinePct is the reference tool's fixed decompression rate for
	// compressed gas: not a player setting.
	gasRefinePct = 95
)

// outputQty is one recipe line: output material and the quantity one
// portion yields before any refine rate.
type outputQty struct {
	materialID int64
	perPortion int64
}

// yieldLine is one material's floored yield for the lot.
type yieldLine struct {
	MaterialID int64
	Quantity   int64
}

// calcInput is one item's comparison. Output prices the materials on
// the chosen Jita side (a missing entry is a missing quote, never a
// price); Adjusted carries the ESI adjusted prices the tax estimates
// on (a missing entry is a gap, not a zero the player agreed to).
type calcInput struct {
	VolumeM3     float64
	Portion      int64
	EffPct       float64
	Outputs      []outputQty
	Output       map[int64]float64
	Adjusted     map[int64]float64
	TaxPct       float64
	CourierISK   float64 // per CourierM3 cubic metres
	CourierM3    float64
	CourierPct   float64 // of the input's Jita buy
	JitaBuy      float64
	JitaBuyKnown bool
}

// calcResult is the per-unit outcome plus the honesty flags the row
// wears: which yields could not be priced, and which terms were
// estimated without one of their inputs.
type calcResult struct {
	Lot               int64
	Yields            []yieldLine
	GrossPerUnit      float64
	TaxPerUnit        float64
	CourierPerUnit    float64
	ValuePerUnit      float64 // gross minus tax: the reprocessed value
	BreakEvenPerUnit  float64 // value minus courier
	MissingOutputs    []int64
	TaxIncomplete     bool
	CourierIncomplete bool
}

// lotBatches is the smallest whole-portion lot of at least minLot
// units, as lot and batch count. A portion the SDE does not give is a
// data gap, not a one-unit portion: ok is false and the item is skipped.
func lotBatches(portion int64) (lot, batches int64, ok bool) {
	if portion <= 0 {
		return 0, 0, false
	}
	if portion >= minLot {
		return portion, 1, true
	}
	batches = (minLot + portion - 1) / portion
	return batches * portion, batches, true
}

// portionYield floors what one lot yields of a material. The small
// epsilon keeps a yield that is mathematically an integer from losing
// a unit to floating-point representation (the reference tool multiplies
// the whole batch, not each portion, and floors once).
func portionYield(batches, perPortion int64, effPct float64) int64 {
	if perPortion <= 0 || effPct <= 0 {
		return 0
	}
	exact := float64(batches) * float64(perPortion) * effPct / 100
	return int64(math.Floor(exact + 1e-9))
}

// computeRepro prices one item's reprocessing per input unit.
func computeRepro(in calcInput) calcResult {
	lot, batches, ok := lotBatches(in.Portion)
	res := calcResult{Lot: lot}
	if !ok || batches <= 0 || in.VolumeM3 <= 0 {
		res.Lot = 0
		return res
	}
	var gross, tax float64
	for _, o := range in.Outputs {
		q := portionYield(batches, o.perPortion, in.EffPct)
		if q <= 0 {
			continue
		}
		res.Yields = append(res.Yields, yieldLine{MaterialID: o.materialID, Quantity: q})
		if price, priced := in.Output[o.materialID]; priced && price > 0 {
			gross += price * float64(q)
		} else {
			res.MissingOutputs = append(res.MissingOutputs, o.materialID)
		}
		if in.TaxPct > 0 {
			adj, priced := in.Adjusted[o.materialID]
			if priced && adj > 0 {
				tax += adj * float64(q) * in.TaxPct / 100
			} else {
				res.TaxIncomplete = true
			}
		}
	}
	sort.Slice(res.Yields, func(i, j int) bool { return res.Yields[i].MaterialID < res.Yields[j].MaterialID })
	sort.Slice(res.MissingOutputs, func(i, j int) bool { return res.MissingOutputs[i] < res.MissingOutputs[j] })

	n := float64(lot)
	res.GrossPerUnit = gross / n
	res.TaxPerUnit = tax / n
	if in.CourierISK > 0 && in.CourierM3 > 0 {
		res.CourierPerUnit += in.VolumeM3 * in.CourierISK / in.CourierM3
	}
	if in.CourierPct > 0 {
		if in.JitaBuyKnown && in.JitaBuy > 0 {
			res.CourierPerUnit += in.JitaBuy * in.CourierPct / 100
		} else {
			res.CourierIncomplete = true
		}
	}
	res.ValuePerUnit = res.GrossPerUnit - res.TaxPerUnit
	res.BreakEvenPerUnit = res.ValuePerUnit - res.CourierPerUnit
	return res
}
