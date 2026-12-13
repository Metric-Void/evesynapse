package reprowatcher

// The hand check from the plan: 1,000 Compressed Veldspar (portion
// 100, 0.001 m³, 400 Tritanium per portion) at a 50% ore rate yields
// 2,000 Tritanium per lot. Jita sells Tritanium at 10 and its highest
// buy is 10; Tritanium's adjusted price is 4. Tax 5%, courier 1,000
// ISK per 1,000 m³ plus 2% of the Jita buy. Everything is per input
// unit, so the figures are small on purpose.

import (
	"math"
	"testing"
)

func compressedVeldspar() calcInput {
	return calcInput{
		VolumeM3: 0.001,
		Portion:  100,
		EffPct:   50,
		Outputs:  []outputQty{{materialID: 34, perPortion: 400}},
		Output:   map[int64]float64{34: 10},
		Adjusted: map[int64]float64{34: 4},
	}
}

func nearly(got, want float64) bool { return math.Abs(got-want) < 1e-9 }

func TestComputeReproHandCheck(t *testing.T) {
	in := compressedVeldspar()
	in.TaxPct = 5
	in.CourierISK = 1000
	in.CourierM3 = 1000
	in.CourierPct = 2
	in.JitaBuy = 10
	in.JitaBuyKnown = true

	got := computeRepro(in)
	if got.Lot != 1000 {
		t.Fatalf("lot = %d, want 1000", got.Lot)
	}
	if len(got.Yields) != 1 || got.Yields[0].Quantity != 2000 {
		t.Fatalf("yields = %+v, want one line of 2,000", got.Yields)
	}
	if !nearly(got.GrossPerUnit, 20) {
		t.Errorf("gross = %v, want 20", got.GrossPerUnit)
	}
	if !nearly(got.TaxPerUnit, 0.4) {
		t.Errorf("tax = %v, want 0.4", got.TaxPerUnit)
	}
	if !nearly(got.CourierPerUnit, 0.201) {
		t.Errorf("courier = %v, want 0.201", got.CourierPerUnit)
	}
	if !nearly(got.ValuePerUnit, 19.6) {
		t.Errorf("value = %v, want 19.6", got.ValuePerUnit)
	}
	if !nearly(got.BreakEvenPerUnit, 19.399) {
		t.Errorf("break-even = %v, want 19.399", got.BreakEvenPerUnit)
	}
	if got.TaxIncomplete || got.CourierIncomplete || len(got.MissingOutputs) != 0 {
		t.Errorf("unexpected flags: %+v", got)
	}
	// Profit is the page's subtraction: the raw side off the
	// break-even. Asks at 10 and at 14 give the plan's figures.
	for raw, want := range map[float64]float64{10: 9.399, 14: 5.399} {
		if profit := got.BreakEvenPerUnit - raw; !nearly(profit, want) {
			t.Errorf("profit at raw %v = %v, want %v", raw, profit, want)
		}
	}
}

func TestComputeReproCourierWithoutJitaBuy(t *testing.T) {
	in := compressedVeldspar()
	in.TaxPct = 5
	in.CourierISK = 1000
	in.CourierM3 = 1000
	in.CourierPct = 2
	// No Jita buy order: the percent charges nothing, the volume
	// fee stays, and the row is flagged rather than quietly cheap.
	got := computeRepro(in)
	if !got.CourierIncomplete {
		t.Fatal("want the courier flagged incomplete")
	}
	if !nearly(got.CourierPerUnit, 0.001) {
		t.Errorf("courier = %v, want the 0.001 volume fee only", got.CourierPerUnit)
	}
	if !nearly(got.BreakEvenPerUnit, 19.599) {
		t.Errorf("break-even = %v, want 19.599", got.BreakEvenPerUnit)
	}
	if profit := got.BreakEvenPerUnit - 10; !nearly(profit, 9.599) {
		t.Errorf("profit = %v, want 9.599", profit)
	}
}

func TestComputeReproUnpricedOutputValuesZero(t *testing.T) {
	// A recipe output without a Jita quote (an unlisted item) adds
	// no value and names itself in MissingOutputs — it must never
	// inherit a price from elsewhere. The in-game tax, though, is
	// charged on the adjusted price whatever the market thinks, so
	// the row's value can go negative: that is the honest reading
	// of the game's own estimate.
	in := compressedVeldspar()
	in.Output = map[int64]float64{}
	in.TaxPct = 5
	in.Adjusted = map[int64]float64{34: 4}
	got := computeRepro(in)
	if got.GrossPerUnit != 0 {
		t.Errorf("gross = %v, want zero", got.GrossPerUnit)
	}
	if !nearly(got.TaxPerUnit, 0.4) {
		t.Errorf("tax = %v, want the game's 0.4 on the adjusted price", got.TaxPerUnit)
	}
	if !nearly(got.ValuePerUnit, -0.4) {
		t.Errorf("value = %v, want -0.4", got.ValuePerUnit)
	}
	if got.TaxIncomplete {
		t.Error("the tax had its adjusted price: no incompleteness")
	}
	if len(got.MissingOutputs) != 1 || got.MissingOutputs[0] != 34 {
		t.Errorf("missing = %v, want [34]", got.MissingOutputs)
	}
}

func TestComputeReproTaxWithoutAdjustedPrice(t *testing.T) {
	in := compressedVeldspar()
	in.TaxPct = 5
	in.Adjusted = map[int64]float64{} // the guide has no price for it
	got := computeRepro(in)
	if !got.TaxIncomplete {
		t.Error("want the tax flagged incomplete")
	}
	if !nearly(got.ValuePerUnit, 20) {
		t.Errorf("value = %v, want the untaxed 20", got.ValuePerUnit)
	}
}

func TestComputeReproMissingPhysicsSkips(t *testing.T) {
	in := compressedVeldspar()
	in.Portion = 0
	if got := computeRepro(in); got.Lot != 0 {
		t.Errorf("lot = %d, want the item skipped", got.Lot)
	}
	in = compressedVeldspar()
	in.VolumeM3 = 0
	if got := computeRepro(in); got.Lot != 0 {
		t.Errorf("lot = %d, want the item skipped", got.Lot)
	}
}

func TestLotBatches(t *testing.T) {
	for _, tc := range []struct {
		portion, lot, batches int64
		ok                    bool
	}{
		{0, 0, 0, false},
		{-5, 0, 0, false},
		{1, 1000, 1000, true},
		{3, 1002, 334, true},
		{100, 1000, 10, true},
		{1000, 1000, 1, true},
		{2000, 2000, 1, true},
	} {
		lot, batches, ok := lotBatches(tc.portion)
		if lot != tc.lot || batches != tc.batches || ok != tc.ok {
			t.Errorf("lotBatches(%d) = %d/%d/%v, want %d/%d/%v",
				tc.portion, lot, batches, ok, tc.lot, tc.batches, tc.ok)
		}
	}
}

func TestPortionYieldFloorsOnce(t *testing.T) {
	for _, tc := range []struct {
		batches, perPortion int64
		effPct              float64
		want                int64
	}{
		{10, 400, 50, 2000}, // the hand check's exact integer
		{10, 100, 33, 330},  // floor of an exact product
		{3, 7, 33, 6},       // 6.93 floors to 6
		{334, 3, 95, 951},   // 334×3×0.95 = 951.9 floors to 951
		{1, 1, 50, 0},       // half a unit is no unit
		{10, 400, 0, 0},
	} {
		if got := portionYield(tc.batches, tc.perPortion, tc.effPct); got != tc.want {
			t.Errorf("portionYield(%d, %d, %v) = %d, want %d",
				tc.batches, tc.perPortion, tc.effPct, got, tc.want)
		}
	}
}
