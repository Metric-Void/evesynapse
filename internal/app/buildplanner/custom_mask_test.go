package buildplanner

import (
	"net/url"
	"reflect"
	"strconv"
	"testing"

	"evesynapse/internal/buildplan"
)

// TestPlanCustomMaskOnServer pins the one compute path: plan.js no
// longer computes, so the server's totals for a reader's override must
// be right. Overriding the only buildable component to buy, starting
// from full build, is exactly the buy-components preset.
func TestPlanCustomMaskOnServer(t *testing.T) {
	res, err := buildplan.Build(planFixtureRecipes(), 1001, buildplan.Input{
		Runs: 1, Prices: planFixturePrices(),
		Adjusted: planFixtureAdjusted(), CostIndex: 0.05,
	})
	if err != nil {
		t.Fatalf("buildPlan: %v", err)
	}
	unitOf := func(id int64) (float64, bool) { return buildplan.UnitPrice(planFixturePrices(), id) }
	p := buildPlanPayload(res, 1001, planFixturePrices(), nil, unitOf, 1, planSlotCount{Mfg: 2, Rx: 1}, nil, planFixtureName, nil)
	comp := -1
	for i, k := range p.Root.Kids {
		if k.Build {
			comp = i
		}
	}
	if comp < 0 {
		t.Fatal("fixture has no buildable component")
	}
	preset, ov, ok := planMaskFromQuery(url.Values{"pmask": {"full"}, "ov": {"0." + strconv.Itoa(comp) + ":b"}})
	if !ok {
		t.Fatal("mask did not parse")
	}
	got := planTotalsFor(res.Root, preset, ov, planFixturePrices(), nil, unitOf, 1, planSlotCount{Mfg: 2, Rx: 1}, nil, planFixtureName)
	if !reflect.DeepEqual(got, p.BuyComp) {
		t.Errorf("full + buy the component = %+v, want the buy-components totals %+v", got, p.BuyComp)
	}
	if _, _, ok := planMaskFromQuery(url.Values{"ov": {"0.x:b"}}); ok {
		t.Error("a malformed path must not parse")
	}
}
