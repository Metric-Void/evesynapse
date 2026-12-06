package buildplanner

// Price-source tests: the resolved price map behind every plan
// figure (the house order), and a supercarrier-shaped payload
// priced from it. The fixture product trades only by contract,
// like a supercarrier: its guide row carries no average, only
// CCP's adjusted figure, which must never stand in as the hull's
// buy price, its sell value or its verdict input.

import (
	"testing"

	"evesynapse/internal/buildplan"
	"evesynapse/internal/fitview"
)

// planFossilAdjusted is the real adjusted price from the Hel's
// guide row (type 22852). It may base job fees (CCP defines the
// fee base on adjusted prices); it must never be a plan price.
const planFossilAdjusted = 18893271495.42

// planCarrierRecipes is a supercarrier-shaped tree: a hull
// built from a manufactured component and a raw mineral.
func planCarrierRecipes() buildplan.Source {
	return planTestSource{
		5001: {BlueprintTypeID: 6001, ProductTypeID: 5001, ProductQuantity: 1, TimeSeconds: 3600, Materials: []buildplan.Material{
			{TypeID: 5002, Quantity: 2}, {TypeID: 34, Quantity: 100},
		}},
		5002: {BlueprintTypeID: 6002, ProductTypeID: 5002, ProductQuantity: 1, TimeSeconds: 600, Materials: []buildplan.Material{
			{TypeID: 34, Quantity: 50},
		}},
	}
}

// planCarrierSources is the stored data behind the carrier
// fixture: the mineral and the component trade in The Forge
// (typical sells on file), the hull trades only by contract
// (a stored estimated sell, no typical).
func planCarrierSources() (ids []int64, values map[int64]fitview.HouseValue) {
	ids = []int64{5001, 5002, 34}
	return ids, planHouse(map[int64]float64{34: 6.5, 5002: 900}, map[int64]float64{5001: 43_000_000_000})
}

// planHouse is house values from typical sells and stored estimates,
// as HouseValues reports them.
func planHouse(typicals, estSells map[int64]float64) map[int64]fitview.HouseValue {
	out := map[int64]fitview.HouseValue{}
	for id, v := range estSells {
		out[id] = fitview.HouseValue{Unit: v, Tier: "estimate", Estimate: true}
	}
	for id, v := range typicals {
		out[id] = fitview.HouseValue{Unit: v, Tier: "typical"}
	}
	return out
}

// TestResolvePlanPricesHouseOrder pins the plan's price map: each
// type at its house value, except that the build-cost tier never
// prices a plan, and a zero or missing value is unpriced. (The guide
// is not an input to resolution at all: no guide figure, average or
// adjusted, can reach a plan price.) Resolved prices ride in
// AveragePrice with the adjusted slot zeroed, so UnitPrice can never
// fall through.
func TestResolvePlanPricesHouseOrder(t *testing.T) {
	ids := []int64{1, 2, 3, 4, 5}
	values := map[int64]fitview.HouseValue{
		1: {Unit: 10, Tier: "typical"},
		2: {Unit: 42, Tier: "estimate", Estimate: true},
		3: {Unit: 0, Tier: "estimate", Estimate: true},
		4: {Unit: 7, Tier: "fallback"},
		5: {Unit: 55, Tier: "build_cost", Build: true},
	}
	out := resolvePlanPrices(ids, values)
	want := map[int64]float64{1: 10, 2: 42, 4: 7}
	if len(out) != len(want) {
		t.Fatalf("resolved %d prices, want %d: %v", len(out), len(want), out)
	}
	for id, price := range want {
		p, ok := out[id]
		if !ok {
			t.Errorf("type %d missing from the resolved map", id)
			continue
		}
		if p.AveragePrice != price || p.AdjustedPrice != 0 {
			t.Errorf("type %d resolved = %+v, want average %v and no adjusted", id, p, price)
		}
		if got, known := buildplan.UnitPrice(out, id); !known || got != price {
			t.Errorf("UnitPrice(%d) = %v/%v, want %v/true", id, got, known, price)
		}
	}
	// 3: a zero value is no price. 5: only a build cost stands
	// behind it. Both stay unpriced.
	for _, id := range []int64{3, 5} {
		if _, ok := out[id]; ok {
			t.Errorf("type %d resolved, want it left unpriced", id)
		}
		if _, known := buildplan.UnitPrice(out, id); known {
			t.Errorf("UnitPrice(%d) known, want unknown", id)
		}
	}
}

// TestPlanCarrierValueIsStoredEstSell:
// priced from the resolved map, the plan's market value for a
// contract-only hull is the stored estimated sell -- the same
// figure the item page renders from true_values -- and the
// guide's adjusted fossil appears in no price role. (The item
// page reads the stored estimated sell verbatim; the planner
// resolving to that same stored figure is what keeps the two
// pages from disagreeing about what the product is worth.)
func TestPlanCarrierValueIsStoredEstSell(t *testing.T) {
	ids, values := planCarrierSources()
	prices := resolvePlanPrices(ids, values)
	if got := prices[5001].AveragePrice; got != values[5001].Unit {
		t.Fatalf("resolved hull price = %v, want the stored estimated sell %v", got, values[5001].Unit)
	}
	res, err := buildplan.Build(planCarrierRecipes(), 5001, buildplan.Input{
		Runs: 1, Prices: prices,
		Adjusted:  map[int64]float64{34: 5.5, 5002: 950, 5001: planFossilAdjusted},
		CostIndex: 0.001,
	})
	if err != nil {
		t.Fatalf("build: %v", err)
	}
	unitOf := func(id int64) (float64, bool) { return buildplan.UnitPrice(prices, id) }
	p := buildPlanPayload(res, 5001, prices, nil, unitOf, 1, planSlotCount{Mfg: 1, Rx: 1}, nil, planFixtureName, nil)

	const wantValue = 4_300_000_000_000 // 43B ISK in cents
	for _, preset := range []planPresetTotals{p.Full, p.Optimized} {
		if preset.Value != wantValue {
			t.Errorf("preset value = %d, want %d (the stored estimated sell)", preset.Value, wantValue)
		}
		if preset.Value == planCents(planFossilAdjusted) {
			t.Errorf("preset value is the guide's adjusted fossil %v", planFossilAdjusted)
		}
		if !preset.Known {
			t.Error("preset value unknown, want known from the estimated sell")
		}
	}
	// Building wins at these figures: the component builds for
	// 325 (50 mineral at the 6.5 typical) against a 900 buy, and
	// the hull's materials total 1,300 ISK against a 43B buy, so
	// the optimized preset builds the root instead of buying it
	// at the fossil -- or at any price on file.
	if p.Optimized.RootBought {
		t.Error("optimized preset bought the root, want it built")
	}
	if p.Optimized.Materials != 130_000 {
		t.Errorf("optimized materials = %d, want 130000 (200 mineral at the 6.5 typical, in cents)", p.Optimized.Materials)
	}
	if !p.Optimized.ProfKnown || p.Optimized.Profit <= 0 {
		t.Errorf("optimized profit = %d (known %v), want a real positive margin against the estimated sell",
			p.Optimized.Profit, p.Optimized.ProfKnown)
	}
}

// TestPlanLeafPricesAtForgeTypical pins the input side: a
// leaf's shopping line prices at its Forge typical sell, the
// price a builder actually pays in Jita -- not at any cluster
// statistic. The fixture mineral's typical (6.5) deliberately
// differs from the averages such a statistic would carry.
func TestPlanLeafPricesAtForgeTypical(t *testing.T) {
	ids, values := planCarrierSources()
	prices := resolvePlanPrices(ids, values)
	res, err := buildplan.Build(planCarrierRecipes(), 5001, buildplan.Input{
		Runs: 1, Prices: prices,
		Adjusted:  map[int64]float64{34: 5.5, 5002: 950, 5001: planFossilAdjusted},
		CostIndex: 0.001,
	})
	if err != nil {
		t.Fatalf("build: %v", err)
	}
	unitOf := func(id int64) (float64, bool) { return buildplan.UnitPrice(prices, id) }
	p := buildPlanPayload(res, 5001, prices, nil, unitOf, 1, planSlotCount{Mfg: 1, Rx: 1}, nil, planFixtureName, nil)
	if len(p.Full.Shopping) != 1 {
		t.Fatalf("full shopping lines = %d, want 1 (the mineral): %+v", len(p.Full.Shopping), p.Full.Shopping)
	}
	line := p.Full.Shopping[0]
	if line.TypeID != 34 || line.Qty != 200 {
		t.Fatalf("shopping line = type %d qty %d, want 34 x 200", line.TypeID, line.Qty)
	}
	if !line.Known || line.Unit != 650 || line.Cost != 130_000 {
		t.Errorf("mineral line = unit %d cost %d known %v, want 650/130000/true (the 6.5 typical)",
			line.Unit, line.Cost, line.Known)
	}
}

// TestPlanUnpricedLeafStaysUnpriced: a type no stored source
// knows must surface as no price data -- an incomplete plan
// that says so -- never a zero-priced line or a statistic.
func TestPlanUnpricedLeafStaysUnpriced(t *testing.T) {
	prices := resolvePlanPrices([]int64{5001, 5002, 34},
		planHouse(map[int64]float64{5002: 900}, map[int64]float64{5001: 43_000_000_000}))
	res, err := buildplan.Build(planCarrierRecipes(), 5001, buildplan.Input{
		Runs: 1, Prices: prices,
		Adjusted:  map[int64]float64{34: 5.5, 5002: 950, 5001: planFossilAdjusted},
		CostIndex: 0.001,
	})
	if err != nil {
		t.Fatalf("build: %v", err)
	}
	if res.Root.CostComplete {
		t.Error("root cost complete with an unpriced mineral, want incomplete")
	}
	unitOf := func(id int64) (float64, bool) { return buildplan.UnitPrice(prices, id) }
	p := buildPlanPayload(res, 5001, prices, nil, unitOf, 1, planSlotCount{Mfg: 1, Rx: 1}, nil, planFixtureName, nil)
	for _, line := range p.Full.Shopping {
		if line.TypeID == 34 && line.Known {
			t.Errorf("unpriced mineral carries a price: %+v", line)
		}
	}
}
