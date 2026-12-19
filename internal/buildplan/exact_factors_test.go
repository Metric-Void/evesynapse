package buildplan

// Exact facility factor tests: product-specific factors apply to the
// node they were resolved for, never flattened from the root into
// children. Legacy scalar factors remain untouched when no exact
// resolver is supplied.

import (
	"errors"
	"math"
	"testing"

	"evesynapse/internal/esi"
)

func exactFactorMap(factors map[int64]FacilityFactors) ExactFactorResolver {
	return func(productID int64) (FacilityFactors, error) {
		f, ok := factors[productID]
		if !ok {
			return FacilityFactors{}, errors.New("unsupported exact product")
		}
		return f, nil
	}
}

func TestPlanExactFactorsPerNode(t *testing.T) {
	type nodeWant struct {
		mat  float64
		time float64
		cost float64
	}
	cases := []struct {
		name          string
		root          nodeWant
		child         nodeWant
		wantMin       int64 // total mineral: root direct + child's
		wantRootM     int64 // root direct mineral only
		wantChildM    int64 // child mineral only
		wantRootSec   int64 // root job seconds
		wantChildSec  int64 // child job seconds
		wantRootJ     float64
		wantChildJ    float64
		wantRootSave  float64
		wantChildSave float64
	}{
		{
			// Root-only rig: the root product matches the rig, the
			// component gets only the structure role bonus.
			name:  "root-only rig",
			root:  nodeWant{0.9702, 0.68, 0.97},
			child: nodeWant{0.99, 0.85, 0.97},
			// root direct ceil(100×.9702)=98; child ceil(100×.99)=99.
			wantMin: 197, wantRootM: 98, wantChildM: 99,
			// root 6000×.68=4080; child 6000×.85=5100.
			wantRootSec: 4080, wantChildSec: 5100,
			// root EIV 10800, child EIV 1200 at index 5% + tax 1% + SCC 4%.
			wantRootJ: 1063.8, wantChildJ: 118.2,
			// root spare 2 component units at 49.5; child spare 9 mineral at 10.
			wantRootSave: 199, wantChildSave: 90,
		},
		{
			// Child-only rig: the component matches the rig, the root
			// gets only the structure role bonus.
			name:    "child-only rig",
			root:    nodeWant{0.99, 0.85, 0.97},
			child:   nodeWant{0.9702, 0.68, 0.97},
			wantMin: 197, wantRootM: 99, wantChildM: 98,
			wantRootSec: 5100, wantChildSec: 4080,
			wantRootJ: 1063.8, wantChildJ: 118.2,
			wantRootSave: 188, wantChildSave: 100,
		},
		{
			// Mixed rigs with distinct factors in all three dimensions:
			// neither node may inherit the other's material, time or cost.
			name:    "mixed rigs",
			root:    nodeWant{0.96, 0.70, 0.90},
			child:   nodeWant{0.95, 0.90, 0.80},
			wantMin: 191, wantRootM: 96, wantChildM: 95,
			wantRootSec: 4200, wantChildSec: 5400,
			// root rate .05×.90+.01+.04=.095; child .05×.80+.01+.04=.09.
			wantRootJ: 1026, wantChildJ: 108,
			wantRootSave: 185, wantChildSave: 90,
		},
	}
	prices := map[int64]esi.MarketPrice{
		34:   {TypeID: 34, AveragePrice: 10},
		1002: {TypeID: 1002, AveragePrice: 500},
		1001: {TypeID: 1001, AveragePrice: 10000},
	}
	adjusted := map[int64]float64{34: 12, 1002: 480}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			resolved := map[int64]bool{}
			resolver := func(productID int64) (FacilityFactors, error) {
				resolved[productID] = true
				switch productID {
				case 1001:
					return FacilityFactors{Material: tc.root.mat, Time: tc.root.time, Cost: tc.root.cost}, nil
				case 1002:
					return FacilityFactors{Material: tc.child.mat, Time: tc.child.time, Cost: tc.child.cost}, nil
				default:
					return FacilityFactors{}, errors.New("leaf must not resolve exact factors")
				}
			}
			res, err := Build(fixtureRecipes(), 1001, Input{
				Runs: 10, Prices: prices, Adjusted: adjusted, CostIndex: 0.05,
				FacilityTax: 0.01,
				// Legacy scalar factors must be ignored for exact plans.
				FacilityMatFactor: 0.5, FacilityTimeFactor: 0.5, FacilityCostFactor: 0.5,
				ExactManufacturing: resolver,
			})
			if err != nil {
				t.Fatalf("Build: %v", err)
			}
			if resolved[34] {
				t.Fatal("leaf product asked for exact manufacturing factors")
			}
			root := res.Root
			if root.FacilityMatFactor != tc.root.mat || root.FacilityTimeFactor != tc.root.time || root.FacilityCostFactor != tc.root.cost {
				t.Errorf("root factors = %+v, want %+v", root, tc.root)
			}
			child := findPlanNode(root, 1002)
			if child == nil || child.Blueprint == nil {
				t.Fatal("component build node missing")
			}
			if child.FacilityMatFactor != tc.child.mat || child.FacilityTimeFactor != tc.child.time || child.FacilityCostFactor != tc.child.cost {
				t.Errorf("child factors = %+v, want %+v", child, tc.child)
			}
			rootMineral := int64(0)
			for _, c := range root.Children {
				if c.TypeID == 34 {
					rootMineral = c.RequiredQty
				}
			}
			childMineral := int64(0)
			for _, c := range child.Children {
				if c.TypeID == 34 {
					childMineral = c.RequiredQty
				}
			}
			if rootMineral != tc.wantRootM || childMineral != tc.wantChildM || rootMineral+childMineral != tc.wantMin {
				t.Errorf("mineral root/child/total = %d/%d/%d, want %d/%d/%d",
					rootMineral, childMineral, rootMineral+childMineral, tc.wantRootM, tc.wantChildM, tc.wantMin)
			}
			if root.TimeSeconds != tc.wantRootSec || child.TimeSeconds != tc.wantChildSec {
				t.Errorf("time root/child = %d/%d, want %d/%d", root.TimeSeconds, child.TimeSeconds, tc.wantRootSec, tc.wantChildSec)
			}
			if !root.JobKnown || !child.JobKnown {
				t.Fatal("job fee unexpectedly unknown")
			}
			if math.Abs(root.JobCost-tc.wantRootJ) > 1e-6 || math.Abs(child.JobCost-tc.wantChildJ) > 1e-6 {
				t.Errorf("job cost root/child = %.4f/%.4f, want %.4f/%.4f",
					root.JobCost, child.JobCost, tc.wantRootJ, tc.wantChildJ)
			}
			if !root.ResearchKnown || !child.ResearchKnown {
				t.Fatal("research saving unexpectedly unknown")
			}
			if math.Abs(root.ResearchSaving-tc.wantRootSave) > 1e-6 || math.Abs(child.ResearchSaving-tc.wantChildSave) > 1e-6 {
				t.Errorf("research saving root/child = %.4f/%.4f, want %.4f/%.4f",
					root.ResearchSaving, child.ResearchSaving, tc.wantRootSave, tc.wantChildSave)
			}
			// Secondary rollups derive from the per-node factors.
			wantLine := float64(tc.wantMin) * 10
			if math.Abs(root.LineCost-wantLine) > 1e-6 || math.Abs(child.LineCost-float64(tc.wantChildM)*10) > 1e-6 {
				t.Errorf("line cost root/child = %.2f/%.2f, want %.2f/%.2f",
					root.LineCost, child.LineCost, wantLine, float64(tc.wantChildM)*10)
			}
			wantBuild := root.LineCost + child.JobCost + root.JobCost
			if math.Abs(root.BuildCost-wantBuild) > 1e-6 {
				t.Errorf("root build cost = %.2f, want %.2f", root.BuildCost, wantBuild)
			}
			if res.TotalSeconds != tc.wantRootSec+tc.wantChildSec {
				t.Errorf("total seconds = %d, want %d", res.TotalSeconds, tc.wantRootSec+tc.wantChildSec)
			}
			if len(res.Shopping) != 1 || res.Shopping[0].TypeID != 34 || res.Shopping[0].Quantity != tc.wantMin {
				t.Errorf("shopping = %+v, want one %d× mineral line", res.Shopping, tc.wantMin)
			}
		})
	}
}

func TestPlanExactFactorsRejectWithoutScalarFallback(t *testing.T) {
	// A child-only failure must reject the plan even when the root
	// resolved and legacy scalar factors are present: never flatten
	// the root's exact factors or fall back to tiers.
	resolved := map[int64]FacilityFactors{
		1001: {Material: 0.9702, Time: 0.68, Cost: 0.97},
	}
	_, err := Build(fixtureRecipes(), 1001, Input{
		Runs: 10, CostIndex: 0.05,
		FacilityMatFactor: 0.5, FacilityTimeFactor: 0.5, FacilityCostFactor: 0.5,
		ExactManufacturing: exactFactorMap(resolved),
	})
	if !errors.Is(err, ErrExactFactorsUnavailable) {
		t.Fatalf("child exact failure = %v, want ErrExactFactorsUnavailable", err)
	}

	// A resolver error at the root is surfaced, not neutralised.
	_, err = Build(fixtureRecipes(), 1001, Input{
		Runs: 1, ExactManufacturing: exactFactorMap(nil),
		FacilityMatFactor: 0.5,
	})
	if !errors.Is(err, ErrExactFactorsUnavailable) {
		t.Fatalf("root exact failure = %v, want ErrExactFactorsUnavailable", err)
	}

	// Invalid exact factors are rejected; zero is not silently ×1 and a
	// negative/NaN/Inf value is never accepted.
	for _, bad := range []FacilityFactors{
		{},
		{Material: 0, Time: 0.85, Cost: 0.97},
		{Material: 0.99, Time: math.NaN(), Cost: 0.97},
		{Material: 0.99, Time: 0.85, Cost: math.Inf(1)},
		{Material: -0.99, Time: 0.85, Cost: 0.97},
	} {
		_, err := Build(fixtureRecipes(), 1001, Input{
			Runs:               1,
			ExactManufacturing: exactFactorMap(map[int64]FacilityFactors{1001: bad, 1002: {Material: 0.99, Time: 0.85, Cost: 0.97}}),
		})
		if !errors.Is(err, ErrExactFactorsUnavailable) {
			t.Fatalf("invalid exact factors %+v = %v, want ErrExactFactorsUnavailable", bad, err)
		}
	}
}

func reactionFixtureRecipes() fixturePlannerSource {
	return fixturePlannerSource{
		3001: {BlueprintTypeID: 3101, ProductTypeID: 3001, ProductQuantity: 1, TimeSeconds: 600,
			Materials: []Material{{TypeID: 3002, Quantity: 1}, {TypeID: 34, Quantity: 10}}},
		3002: {BlueprintTypeID: 3102, ProductTypeID: 3002, ProductQuantity: 1, TimeSeconds: 100, Reaction: true,
			Materials: []Material{{TypeID: 34, Quantity: 5}}},
	}
}

func TestPlanExactFactorsReactionPerNode(t *testing.T) {
	prices := map[int64]esi.MarketPrice{
		34:   {TypeID: 34, AveragePrice: 10},
		3002: {TypeID: 3002, AveragePrice: 500},
	}
	adjusted := map[int64]float64{34: 12, 3002: 100}
	mfgCalls := map[int64]int{}
	rxCalls := map[int64]int{}
	res, err := Build(reactionFixtureRecipes(), 3001, Input{
		Runs: 10, Prices: prices, Adjusted: adjusted, CostIndex: 0.05,
		FacilityTax: 0.01,
		// Manufacturing exact factors apply only to manufacturing nodes.
		ExactManufacturing: func(productID int64) (FacilityFactors, error) {
			mfgCalls[productID]++
			if productID != 3001 {
				return FacilityFactors{}, errors.New("non-manufacturing node resolved as manufacturing")
			}
			return FacilityFactors{Material: 0.99, Time: 0.85, Cost: 0.97}, nil
		},
		// Embedded reaction node gets its own exact reaction factors.
		ExactReaction: func(productID int64) (FacilityFactors, error) {
			rxCalls[productID]++
			if productID != 3002 {
				return FacilityFactors{}, errors.New("non-reaction node resolved as reaction")
			}
			return FacilityFactors{Material: 0.9702, Time: 0.68, Cost: 0.90}, nil
		},
		// Legacy scalar reaction fields must be ignored when exact
		// reaction factors are supplied.
		Reaction: ReactionFacility{MatFactor: 0.5, TimeFactor: 0.4, CostFactor: 0.3, CostIndex: 0.05, Tax: 0.01},
	})
	if err != nil {
		t.Fatalf("Build: %v", err)
	}
	if mfgCalls[3001] != 1 || len(mfgCalls) != 1 {
		t.Errorf("manufacturing resolver calls = %v, want only root 3001", mfgCalls)
	}
	if rxCalls[3002] != 1 || len(rxCalls) != 1 {
		t.Errorf("reaction resolver calls = %v, want only reaction 3002", rxCalls)
	}
	root := res.Root
	rx := findPlanNode(root, 3002)
	if rx == nil || rx.Blueprint == nil || !rx.Blueprint.Reaction {
		t.Fatal("reaction child missing")
	}
	if rx.FacilityMatFactor != 0.9702 || rx.FacilityTimeFactor != 0.68 || rx.FacilityCostFactor != 0.90 {
		t.Errorf("reaction factors = mat %v time %v cost %v", rx.FacilityMatFactor, rx.FacilityTimeFactor, rx.FacilityCostFactor)
	}
	// Root needs ceil(1×10×0.99)=10 reaction runs; reaction consumes
	// ceil(5×10×0.9702)=49 mineral; root direct consumes 99.
	if rx.Runs != 10 {
		t.Errorf("reaction runs = %d, want 10", rx.Runs)
	}
	rxMineral := int64(0)
	for _, c := range rx.Children {
		if c.TypeID == 34 {
			rxMineral = c.RequiredQty
		}
	}
	rootMineral := int64(0)
	for _, c := range root.Children {
		if c.TypeID == 34 {
			rootMineral = c.RequiredQty
		}
	}
	if rxMineral != 49 || rootMineral != 99 {
		t.Errorf("mineral root/reaction = %d/%d, want 99/49", rootMineral, rxMineral)
	}
	// Seconds: root 600×10×.85=5100; reaction 100×10×.68=680.
	if root.TimeSeconds != 5100 || rx.TimeSeconds != 680 {
		t.Errorf("time root/reaction = %d/%d, want 5100/680", root.TimeSeconds, rx.TimeSeconds)
	}
	// Reaction fee base 5×10×12=600 at .05×.90+.01+.04=.095 → 57.
	// Research saving is not applicable to formulas.
	if math.Abs(rx.JobCost-57) > 1e-6 {
		t.Errorf("reaction job cost = %.4f, want 57", rx.JobCost)
	}
	if rx.ResearchSaving != 0 || !rx.ResearchKnown {
		t.Errorf("reaction research = %.4f/%v, want 0/true", rx.ResearchSaving, rx.ResearchKnown)
	}

	// Missing exact reaction factors reject the plan instead of using the
	// legacy reaction facility or manufacturing factors.
	_, err = Build(reactionFixtureRecipes(), 3001, Input{
		Runs: 1, CostIndex: 0.05,
		ExactManufacturing: func(int64) (FacilityFactors, error) {
			return FacilityFactors{Material: 0.99, Time: 0.85, Cost: 0.97}, nil
		},
		ExactReaction: func(int64) (FacilityFactors, error) {
			return FacilityFactors{}, errors.New("reaction fit unsupported")
		},
		Reaction: ReactionFacility{MatFactor: 0.5, TimeFactor: 0.4, CostIndex: 0.05},
	})
	if !errors.Is(err, ErrExactFactorsUnavailable) {
		t.Fatalf("missing exact reaction = %v, want ErrExactFactorsUnavailable", err)
	}
}

func TestPlanLegacyReactionScalarPreserved(t *testing.T) {
	res, err := Build(reactionFixtureRecipes(), 3001, Input{
		Runs: 10, CostIndex: 0.05,
		Reaction: ReactionFacility{MatFactor: 0.5, TimeFactor: 0.4, CostIndex: 0.05, Tax: 0.01},
	})
	if err != nil {
		t.Fatalf("Build: %v", err)
	}
	rx := findPlanNode(res.Root, 3002)
	if rx == nil || rx.FacilityMatFactor != 0.5 || rx.FacilityTimeFactor != 0.4 || rx.FacilityCostFactor != 1 {
		t.Fatalf("legacy reaction factors = %+v", rx)
	}
	// Legacy reaction leg: 5×10×0.5 = 25 mineral; time 100×10×0.4=400.
	if rx.TimeSeconds != 400 {
		t.Errorf("legacy reaction time = %d, want 400", rx.TimeSeconds)
	}
	if rx.FacilityCostFactor != 1 {
		t.Errorf("legacy reaction cost factor = %v, want 1", rx.FacilityCostFactor)
	}
}

func TestUnitCosterExactFactorsPerNode(t *testing.T) {
	leaf := tvLeafPrice(map[int64]float64{34: 10, 35: 100})
	adjusted := tvAdjusted()
	adjusted[5001] = 100
	resolver := exactFactorMap(map[int64]FacilityFactors{
		5001: {Material: 0.5, Time: 1, Cost: 0.8},
		5003: {Material: 0.8, Time: 1, Cost: 0.5},
	})
	c := NewUnitCoster(tvSource(), leaf, adjusted, CostProfile{
		RootME: 2, ComponentME: 10, MatFactor: 0.95, CostFactor: 0.9,
		CostIndex: 0.05, FacilityTax: 0.0025, ExactFactors: resolver,
	})
	// Component 5001 uses its own exact factors, not the scalar profile:
	// ceil(10×.9×.5)=5 of 34 (50) + ceil(2×.9×.5)=1 of 35 (100)
	// = 150 materials + fee on EIV 260 at .05×.8+.0025+.04 = 21.45.
	if got, ok := c.UnitCost(5001); !ok || math.Abs(got-171.45) > 1e-6 {
		t.Fatalf("UnitCost(5001) exact = %v, %v; want 171.45, true", got, ok)
	}
	// Root 5003 uses its own .8 material / .5 cost factors; the
	// component beneath keeps 5001's factors.
	// Component need ceil(4×.98×.8)=4 at 171.45 = 685.80.
	// Mineral ceil(100×.98×.8)=79 at 10 = 790.
	// Root fee on EIV (4×100+100×8=1200) at .05×.5+.0025+.04 = 81.
	// Total 1556.80.
	if got, ok := c.RootCost(5003); !ok || math.Abs(got-1556.8) > 1e-6 {
		t.Errorf("RootCost(5003) exact = %v, %v; want 1556.80, true", got, ok)
	}

	// Unsupported exact factors omit the cost instead of falling back to
	// the scalar MatFactor/CostFactor profile.
	missingChild := exactFactorMap(map[int64]FacilityFactors{
		5003: {Material: 0.8, Time: 1, Cost: 0.5},
	})
	c2 := NewUnitCoster(tvSource(), leaf, adjusted, CostProfile{
		RootME: 2, ComponentME: 10, MatFactor: 0.95, CostFactor: 0.9, ExactFactors: missingChild,
	})
	if _, ok := c2.UnitCost(5003); ok {
		t.Error("RootCost/UnitCost priced with a missing child exact factor")
	}
	if _, ok := c2.UnitCost(5001); ok {
		t.Error("UnitCost(5001) priced with a missing exact factor")
	}
}
