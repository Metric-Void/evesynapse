package buildplanner

// Exact Build Planner factor tests: root and child nodes carry their
// own product-specific factors through the engine, payload DTO and
// preset totals, with no scalar fallback when a fit is unsupported.

import (
	"errors"
	"math"
	"testing"

	"evesynapse/internal/app/industryfac"
	"evesynapse/internal/buildplan"
	"evesynapse/internal/esi"
	"evesynapse/internal/industryrules"
)

func TestPayloadExactFactorsPerNode(t *testing.T) {
	res, err := buildplan.Build(planFixtureRecipes(), 1001, buildplan.Input{
		Runs: 10, Prices: planFixturePrices(),
		Adjusted: planFixtureAdjusted(), CostIndex: 0.05,
		// Legacy scalar factors would flatten .9702/.68/.97 everywhere;
		// exact factors below differ per node and must all be used.
		FacilityMatFactor: 0.9702, FacilityTimeFactor: 0.68, FacilityCostFactor: 0.97,
		ExactManufacturing: func(productID int64) (buildplan.FacilityFactors, error) {
			switch productID {
			case 1001: // root-only rig: root gets the rig, child only hull
				return buildplan.FacilityFactors{Material: 0.95, Time: 0.80, Cost: 0.90}, nil
			case 1002:
				return buildplan.FacilityFactors{Material: 0.99, Time: 0.70, Cost: 0.95}, nil
			default:
				return buildplan.FacilityFactors{}, errors.New("leaf exact factors requested")
			}
		},
	})
	if err != nil {
		t.Fatalf("Build: %v", err)
	}
	unitOf := func(id int64) (float64, bool) { return buildplan.UnitPrice(planFixturePrices(), id) }
	// Trained-skill time factor 0.8 must scale each node's exact time.
	p := buildPlanPayload(res, 1001, planFixturePrices(), nil, unitOf, 0.8, planSlotCount{Mfg: 2, Rx: 1}, nil, planFixtureName, nil)

	if p.Root.TimeSec != 3840 { // root 6000×.80=4800 engine seconds, ×0.8 skills
		t.Errorf("root timeSec = %d, want 3840", p.Root.TimeSec)
	}
	if p.Root.Job != 51000 || p.Root.JobKnown != true { // 6000 EIV × (.05×.90+.04) = 510
		t.Errorf("root job = %d/%v, want 51000/true", p.Root.Job, p.Root.JobKnown)
	}
	if p.Root.Save != 9000 || p.Root.SaveKnown != true { // 9 mineral spare at 10 (base-1 component floor holds)
		t.Errorf("root save = %d/%v, want 9000/true", p.Root.Save, p.Root.SaveKnown)
	}
	var child *planNodeDTO
	for _, k := range p.Root.Kids {
		if k.ID == 1002 {
			child = k
		}
	}
	if child == nil {
		t.Fatal("component child 1002 missing from payload")
	}
	if child.TimeSec != 1680 { // child 3000×.70=2100 engine seconds, ×0.8 skills
		t.Errorf("child timeSec = %d, want 1680", child.TimeSec)
	}
	if child.Job != 5250 || child.JobKnown != true { // 600 EIV × (.05×.95+.04) = 52.50
		t.Errorf("child job = %d/%v, want 5250/true", child.Job, child.JobKnown)
	}
	if child.Save != 5000 || child.SaveKnown != true { // 5 mineral spare at 10
		t.Errorf("child save = %d/%v, want 5000/true", child.Save, child.SaveKnown)
	}

	// Preset totals derive from the same per-node tree: 95 root mineral +
	// 50 child mineral = 145 at 10 ISK; fees root 510 + child 52.50.
	if p.Full.Materials != 145000 || p.Full.Fees != 56250 || p.Full.Landed != 201250 {
		t.Errorf("full money = %d/%d/%d, want 145000/56250/201250", p.Full.Materials, p.Full.Fees, p.Full.Landed)
	}
	if p.BuyComp.Materials != 595000 || p.BuyComp.Fees != 51000 || p.BuyComp.Landed != 646000 {
		t.Errorf("buycomp money = %d/%d/%d, want 595000/51000/646000", p.BuyComp.Materials, p.BuyComp.Fees, p.BuyComp.Landed)
	}
	if p.BuyComp.Bought != 500000 || p.BuyComp.Built != 95000 {
		t.Errorf("buycomp bought/built = %d/%d, want 500000/95000", p.BuyComp.Bought, p.BuyComp.Built)
	}

	// Custom server mask uses the same per-node numbers.
	custom := planTotalsFor(res.Root, planPresetFull, map[string]bool{"0.1": true}, planFixturePrices(), nil, unitOf, 0.8, planSlotCount{Mfg: 2, Rx: 1}, nil, planFixtureName)
	if custom.Materials != p.BuyComp.Materials || custom.Fees != p.BuyComp.Fees {
		t.Errorf("custom full-with-child-buy = %d/%d, want %d/%d",
			custom.Materials, custom.Fees, p.BuyComp.Materials, p.BuyComp.Fees)
	}
}

func TestExactResolverAdapterMemoizesAndPropagatesFailures(t *testing.T) {
	calls := map[int64]int{}
	resolver := exactManufacturingResolver(func(productID int64) (industryfac.ExactFactors, error) {
		calls[productID]++
		switch productID {
		case 1001:
			return industryfac.ExactFactors{Factors: industryrules.Factors{Material: 0.95, Time: 0.80, Cost: 0.90}}, nil
		case 1002:
			return industryfac.ExactFactors{Factors: industryrules.Factors{Material: 0.99, Time: 0.70, Cost: 0.95}}, nil
		default:
			return industryfac.ExactFactors{}, errors.New("no supported fit")
		}
	})
	res, err := buildplan.Build(planFixtureRecipes(), 1001, buildplan.Input{
		Runs: 10, ExactManufacturing: resolver,
	})
	if err != nil {
		t.Fatalf("Build: %v", err)
	}
	if res.Root.FacilityMatFactor != 0.95 || findNode(res.Root, 1002).FacilityMatFactor != 0.99 {
		t.Fatalf("resolved factors not applied per node")
	}
	if calls[1001] != 1 || calls[1002] != 1 || len(calls) != 2 {
		t.Fatalf("resolver calls = %v, want one each for 1001 and 1002", calls)
	}

	// A child-only failure rejects the exact plan; scalar legacy fields
	// are never used as a fallback.
	failing := exactManufacturingResolver(func(productID int64) (industryfac.ExactFactors, error) {
		if productID == 1001 {
			return industryfac.ExactFactors{Factors: industryrules.Factors{Material: 0.95, Time: 0.80, Cost: 0.90}}, nil
		}
		return industryfac.ExactFactors{}, errors.New("child service unsupported")
	})
	_, err = buildplan.Build(planFixtureRecipes(), 1001, buildplan.Input{
		Runs: 1, FacilityMatFactor: 0.5, FacilityTimeFactor: 0.5, FacilityCostFactor: 0.5,
		ExactManufacturing: failing,
	})
	if !errors.Is(err, buildplan.ErrExactFactorsUnavailable) {
		t.Fatalf("child exact failure = %v, want ErrExactFactorsUnavailable", err)
	}
}

func findNode(root *buildplan.Node, typeID int64) *buildplan.Node {
	var hit *buildplan.Node
	buildplan.Walk(root, func(n *buildplan.Node) {
		if hit == nil && n.TypeID == typeID {
			hit = n
		}
	})
	return hit
}

func TestExactReactionResolverAppliesReactionsSkillOnce(t *testing.T) {
	source := planTestSource{
		4001: {BlueprintTypeID: 4101, ProductTypeID: 4001, ProductQuantity: 1, TimeSeconds: 600, Materials: []buildplan.Material{
			{TypeID: 4002, Quantity: 1}, {TypeID: 34, Quantity: 10},
		}},
		4002: {BlueprintTypeID: 4102, ProductTypeID: 4002, ProductQuantity: 1, TimeSeconds: 100, Reaction: true, Materials: []buildplan.Material{
			{TypeID: 34, Quantity: 5},
		}},
	}
	prices := map[int64]esi.MarketPrice{
		34:   {TypeID: 34, AveragePrice: 10},
		4002: {TypeID: 4002, AveragePrice: 500},
	}
	adjusted := map[int64]float64{34: 12, 4002: 100}
	calls := map[int64]int{}
	rxResolver := exactReactionResolver(func(productID int64) (industryfac.ExactFactors, error) {
		calls[productID]++
		if productID != 4002 {
			return industryfac.ExactFactors{}, errors.New("unexpected reaction product")
		}
		return industryfac.ExactFactors{Factors: industryrules.Factors{Material: 0.9702, Time: 0.735, Cost: 0.90}}, nil
	}, reactionSkillTimeFactor(5))
	mfgResolver := exactManufacturingResolver(func(productID int64) (industryfac.ExactFactors, error) {
		if productID != 4001 {
			return industryfac.ExactFactors{}, errors.New("unexpected manufacturing product")
		}
		return industryfac.ExactFactors{Factors: industryrules.Factors{Material: 0.99, Time: 0.85, Cost: 0.97}}, nil
	})
	if got := reactionSkillTimeFactor(5); math.Abs(got-0.8) > 1e-9 {
		t.Fatalf("skill factor at V = %v, want 0.8", got)
	}
	if got := reactionSkillTimeFactor(7); math.Abs(got-0.8) > 1e-9 {
		t.Fatalf("skill factor clamped above V = %v, want 0.8", got)
	}
	if got := reactionSkillTimeFactor(-2); got != 1 {
		t.Fatalf("skill factor below 0 = %v, want 1", got)
	}
	res, err := buildplan.Build(source, 4001, buildplan.Input{
		Runs: 10, Prices: prices, Adjusted: adjusted, CostIndex: 0.05, FacilityTax: 0.01,
		ExactManufacturing: mfgResolver,
		ExactReaction:      rxResolver,
		Reaction:           buildplan.ReactionFacility{MatFactor: 0.5, TimeFactor: 0.4, CostFactor: 0.3, CostIndex: 0.05, Tax: 0.01},
	})
	if err != nil {
		t.Fatalf("Build: %v", err)
	}
	if calls[4002] != 1 || len(calls) != 1 {
		t.Fatalf("reaction resolver calls = %v, want once for 4002", calls)
	}
	rx := findNode(res.Root, 4002)
	if rx == nil || rx.Blueprint == nil || !rx.Blueprint.Reaction {
		t.Fatal("reaction child missing")
	}
	// 0.735 hull+rig time × 0.8 Reactions V = 0.588; 100s × 10 runs × 0.588 = 588s.
	if rx.FacilityTimeFactor != 0.588 || rx.TimeSeconds != 588 {
		t.Errorf("reaction time factor/seconds = %v/%d, want 0.588/588", rx.FacilityTimeFactor, rx.TimeSeconds)
	}
	// Material exact 0.9702 and cost exact 0.90 are untouched by the skill.
	if rx.FacilityMatFactor != 0.9702 || rx.FacilityCostFactor != 0.90 {
		t.Errorf("reaction material/cost factors = %v/%v, want 0.9702/0.90", rx.FacilityMatFactor, rx.FacilityCostFactor)
	}
	rxMineral := int64(0)
	for _, c := range rx.Children {
		if c.TypeID == 34 {
			rxMineral = c.RequiredQty
		}
	}
	if rxMineral != 49 {
		t.Errorf("reaction mineral = %d, want 49", rxMineral)
	}
	if math.Abs(rx.JobCost-57) > 1e-6 {
		t.Errorf("reaction job cost = %.4f, want 57", rx.JobCost)
	}
	// Payload applies the manufacturing skill factor only to manufacturing
	// nodes; the reaction node already carries the single Reactions skill.
	unitOf := func(id int64) (float64, bool) { return buildplan.UnitPrice(prices, id) }
	p := buildPlanPayload(res, 4001, prices, nil, unitOf, 0.5, planSlotCount{Mfg: 2, Rx: 1}, nil, planFixtureName, nil)
	if p.Root.TimeSec != 2550 { // 6000×.85=5100 manufacturing engine seconds ×0.5 skills
		t.Errorf("root timeSec = %d, want 2550", p.Root.TimeSec)
	}
	var rxD *planNodeDTO
	for _, k := range p.Root.Kids {
		if k.ID == 4002 {
			rxD = k
		}
	}
	if rxD == nil || rxD.TimeSec != 588 {
		t.Errorf("reaction DTO timeSec = %+v, want 588 (skill applied once)", rxD)
	}

	// A failing exact reaction lookup is surfaced and never falls back to the
	// legacy scalar reaction facility.
	failing := exactReactionResolver(func(int64) (industryfac.ExactFactors, error) {
		return industryfac.ExactFactors{}, errors.New("reaction service unsupported")
	}, reactionSkillTimeFactor(5))
	_, err = buildplan.Build(source, 4001, buildplan.Input{
		Runs: 1, ExactManufacturing: mfgResolver, ExactReaction: failing,
		Reaction: buildplan.ReactionFacility{MatFactor: 0.5, TimeFactor: 0.4, CostIndex: 0.05},
	})
	if !errors.Is(err, buildplan.ErrExactFactorsUnavailable) {
		t.Fatalf("failing exact reaction = %v, want ErrExactFactorsUnavailable", err)
	}
}
