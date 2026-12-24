package reprowatcher

// The hand check: 100 Compressed Veldspar (portion
// 100, 0.001 m³, 400 Tritanium per portion) at a 50% ore rate yields
// 200 Tritanium per portion. Jita sells Tritanium at 10 and its highest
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

func TestValueTooltipUsesLotYieldAndOutputQuote(t *testing.T) {
	in := compressedVeldspar()
	in.Outputs = append(in.Outputs, outputQty{35, 20}, outputQty{36, 4})
	in.TaxPct = 5
	in.CourierISK, in.CourierM3 = 1000, 1000
	fig := typeFigures{effKind: "Ore", effPct: in.EffPct, calc: computeRepro(in), nonMarket: []int64{36}}
	tip := tooltip(map[int64]string{34: "Tritanium", 35: "Pyerite", 36: "Residue"}, fig)
	want := []tooltipItem{
		{"Tritanium", "200", "10"},
		{"Pyerite", "10", "no Jita quote"},
		{"Residue", "2", "not on the market, zero value"},
	}
	if len(tip.Items) != len(want) {
		t.Fatalf("unexpected yields: %+v", tip.Items)
	}
	for i, item := range want {
		if tip.Items[i] != item {
			t.Errorf("yield %d = %+v, want %+v", i, tip.Items[i], item)
		}
	}
	if tip.Heading != "Ore at 50% · Reprocess unit: 100" || tip.Summary != "Value 19.6 ISK/unit after 0.4 ISK tax · Courier 0.001 ISK/unit." {
		t.Errorf("unexpected valuation details: %+v", tip)
	}
}

func TestComputeReproHandCheck(t *testing.T) {
	in := compressedVeldspar()
	in.TaxPct = 5
	in.CourierISK = 1000
	in.CourierM3 = 1000
	in.CourierPct = 2
	in.JitaBuy = 10
	in.JitaBuyKnown = true

	got := computeRepro(in)
	if got.Lot != 100 {
		t.Fatalf("lot = %d, want 100", got.Lot)
	}
	if len(got.Yields) != 1 || got.Yields[0].Quantity != 200 {
		t.Fatalf("yields = %+v, want one line of 200", got.Yields)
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

func TestPortionYieldFloorsOnce(t *testing.T) {
	for _, tc := range []struct {
		perPortion int64
		effPct     float64
		want       int64
	}{
		{400, 50, 200},
		{100, 33, 33},
		{7, 33, 2},
		{3, 95, 2},
		{1, 50, 0},
		{400, 0, 0},
	} {
		if got := portionYield(tc.perPortion, tc.effPct); got != tc.want {
			t.Errorf("portionYield(%d, %v) = %d, want %d",
				tc.perPortion, tc.effPct, got, tc.want)
		}
	}
}

func TestComputeReproUsesSinglePortion(t *testing.T) {
	for _, portion := range []int64{1, 3, 100, 2000} {
		in := compressedVeldspar()
		in.Portion = portion
		in.Outputs = []outputQty{{materialID: 34, perPortion: 3}}
		in.EffPct = 50
		got := computeRepro(in)
		if got.Lot != portion || len(got.Yields) != 1 || got.Yields[0].Quantity != 1 || !nearly(got.GrossPerUnit, 10/float64(portion)) {
			t.Errorf("portion %d: got %+v", portion, got)
		}
	}
}
