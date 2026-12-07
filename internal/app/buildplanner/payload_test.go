package buildplanner

// Payload tests: preset economics, the bought/built split, and
// the slot-aware schedule around a hand-built engine result.
// These pin the server side of the client cross-check.

import (
	"fmt"
	"strings"
	"testing"

	"evesynapse/internal/buildplan"
	db "evesynapse/internal/db/sqlc"
	"evesynapse/internal/esi"
)

// planTestSource is a map-backed recipe source for payload tests.
type planTestSource map[int64]*buildplan.Blueprint

func (s planTestSource) BlueprintForProduct(id int64) (*buildplan.Blueprint, bool) {
	b, ok := s[id]
	return b, ok
}

// planFixtureRecipes is a two-level tree: the root builds from
// one component (own blueprint, 300s at TE0) and mineral, each
// priced so optimized buys nothing.
func planFixtureRecipes() buildplan.Source {
	return planTestSource{
		1001: {BlueprintTypeID: 2001, ProductTypeID: 1001, ProductQuantity: 1, TimeSeconds: 600, Materials: []buildplan.Material{
			{TypeID: 1002, Quantity: 1}, {TypeID: 34, Quantity: 10},
		}},
		1002: {BlueprintTypeID: 2002, ProductTypeID: 1002, ProductQuantity: 1, TimeSeconds: 300, Materials: []buildplan.Material{
			{TypeID: 34, Quantity: 5},
		}},
	}
}

func planFixtureName(id int64) string { return fmt.Sprintf("Type %d", id) }

func planFixturePrices() map[int64]esi.MarketPrice {
	return map[int64]esi.MarketPrice{
		34:   {TypeID: 34, AveragePrice: 10},
		1002: {TypeID: 1002, AveragePrice: 500},
	}
}

func planFixtureAdjusted() map[int64]float64 { return map[int64]float64{34: 12, 1002: 480} }

// TestPlanPayloadPresets: optimized matches full when building
// saves everywhere; buy-components prunes the subtree; every
// preset's bought+built equals its materials.
func TestPlanPayloadPresets(t *testing.T) {
	res, err := buildplan.Build(planFixtureRecipes(), 1001, buildplan.Input{
		Runs: 1, Prices: planFixturePrices(),
		Adjusted: planFixtureAdjusted(), CostIndex: 0.05,
	})
	if err != nil {
		t.Fatalf("buildPlan: %v", err)
	}
	unitOf := func(id int64) (float64, bool) { return buildplan.UnitPrice(planFixturePrices(), id) }
	p := buildPlanPayload(res, 1001, planFixturePrices(), nil, unitOf, 1, planSlotCount{Mfg: 2, Rx: 1}, nil, planFixtureName, nil)
	if len(p.Root.Kids) != 2 {
		t.Fatalf("root kids = %d, want 2", len(p.Root.Kids))
	}
	// Optimized == full here: the component costs 50 to build
	// against 500 to buy. Materials 150 (50 under the
	// component + 100 direct). Fees are charged on the estimated
	// item value at index 5% plus the 4% SCC surcharge (no
	// facility tax given): (480 + 120) × 0.09 = 54 at the root
	// plus 60 × 0.09 = 5.40 at the component.
	for _, preset := range []planPresetTotals{p.Full, p.Optimized} {
		if preset.Materials != 15000 || preset.Fees != 5940 || preset.Landed != 20940 {
			t.Errorf("preset money = %v/%v/%v, want 15000/5940/20940",
				preset.Materials, preset.Fees, preset.Landed)
		}
		if !preset.FeesKnown || !preset.Complete {
			t.Errorf("preset known = fees %v complete %v, want true/true", preset.FeesKnown, preset.Complete)
		}
		if preset.Bought+preset.Built != preset.Materials {
			t.Errorf("bought %v + built %v != materials %v", preset.Bought, preset.Built, preset.Materials)
		}
		if preset.Bought != 0 || preset.Built != 15000 {
			t.Errorf("bought/built = %v/%v, want 0/15000 (everything built)", preset.Bought, preset.Built)
		}
	}
	// Buy-components: the root still builds (100 direct mineral
	// + fee), the component is bought at 500.
	b := p.BuyComp
	if b.Materials != 60000 || b.Fees != 5400 || b.Landed != 65400 {
		t.Errorf("buycomp money = %v/%v/%v, want 60000/5400/65400", b.Materials, b.Fees, b.Landed)
	}
	if b.Bought != 50000 || b.Built != 10000 {
		t.Errorf("buycomp bought/built = %v/%v, want 50000/10000", b.Bought, b.Built)
	}
	if len(b.Shopping) != 2 {
		t.Fatalf("buycomp shopping lines = %d, want 2", len(b.Shopping))
	}
}

// TestPlanPayloadSchedule: two slots run the component, then
// the root; the critical path covers both jobs.
func TestPlanPayloadSchedule(t *testing.T) {
	res, err := buildplan.Build(planFixtureRecipes(), 1001, buildplan.Input{
		Runs: 1, Prices: planFixturePrices(),
		Adjusted: planFixtureAdjusted(), CostIndex: 0.05,
	})
	if err != nil {
		t.Fatalf("buildPlan: %v", err)
	}
	unitOf := func(id int64) (float64, bool) { return buildplan.UnitPrice(planFixturePrices(), id) }
	p := buildPlanPayload(res, 1001, planFixturePrices(), nil, unitOf, 1, planSlotCount{Mfg: 2, Rx: 1}, nil, planFixtureName, nil)
	if p.Optimized.Elapsed != 900 {
		t.Errorf("elapsed = %v, want 900 (300 then 600)", p.Optimized.Elapsed)
	}
	if len(p.Optimized.Jobs) != 2 {
		t.Fatalf("jobs = %d, want 2", len(p.Optimized.Jobs))
	}
	var crit int
	for _, j := range p.Optimized.Jobs {
		if j.Critical {
			crit++
		}
		if j.Start < 0 || j.End <= j.Start {
			t.Errorf("job %+v has a non-positive span", j)
		}
	}
	if crit != 2 {
		t.Errorf("critical jobs = %d, want 2 (the whole chain)", crit)
	}
	if p.BuyComp.Elapsed != 600 || len(p.BuyComp.Jobs) != 1 {
		t.Errorf("buycomp elapsed/jobs = %v/%d, want 600/1", p.BuyComp.Elapsed, len(p.BuyComp.Jobs))
	}
}

// TestPlanShoppingKnownNodeCoversPricedLines locks the contract
// the client's shopping lookup relies on. The engine prices
// shortfalls only, so a stock-covered leaf carries no price while
// a deeper twin of the same type can be priced; the client must
// resolve the priced twin, not the first twin. Stock here covers
// the direct Tritanium (10 of 12) but not the nested shortfall
// (5 needed, 2 left), which is the shape that once tripped the
// client/server cross-check.
func TestPlanShoppingKnownNodeCoversPricedLines(t *testing.T) {
	prices := planFixturePrices()
	res, err := buildplan.Build(planFixtureRecipes(), 1001, buildplan.Input{
		Runs: 1, Prices: prices, Adjusted: planFixtureAdjusted(),
		CostIndex: 0.05, Stock: map[int64]int64{34: 12},
	})
	if err != nil {
		t.Fatalf("buildPlan: %v", err)
	}
	unitOf := func(id int64) (float64, bool) { return buildplan.UnitPrice(prices, id) }
	p := buildPlanPayload(res, 1001, prices, nil, unitOf, 1, planSlotCount{Mfg: 2, Rx: 1}, nil, planFixtureName, nil)

	known := map[int64]int64{}
	var walk func(n *planNodeDTO)
	walk = func(n *planNodeDTO) {
		if n == nil {
			return
		}
		if n.Known {
			if _, ok := known[n.ID]; !ok {
				known[n.ID] = n.Unit
			}
		}
		for _, k := range n.Kids {
			walk(k)
		}
	}
	walk(p.Root)
	// Shape guard: Tritanium must appear twice with mixed
	// pricing, or this test no longer exercises the hazard.
	seen, priced := 0, 0
	var recount func(n *planNodeDTO)
	recount = func(n *planNodeDTO) {
		if n == nil {
			return
		}
		if n.ID == 34 {
			seen++
			if n.Known {
				priced++
			}
		}
		for _, k := range n.Kids {
			recount(k)
		}
	}
	recount(p.Root)
	if seen != 2 || priced != 1 {
		t.Fatalf("tritanium twins = %d nodes %d priced, want 2/1 (covered direct, short nested)", seen, priced)
	}
	// Contract: every priced shopping line resolves to a priced
	// tree node with the same unit.
	for _, preset := range []planPresetTotals{p.Full, p.Optimized, p.BuyComp} {
		for _, line := range preset.Shopping {
			if !line.Known {
				continue
			}
			u, ok := known[line.TypeID]
			if !ok || u != line.Unit {
				t.Errorf("shopping %+v resolves to node unit %v ok=%v, want a priced twin", line, u, ok)
			}
		}
	}
	// The nested shortfall is the only Tritanium line here.
	if len(p.Optimized.Shopping) != 1 || p.Optimized.Shopping[0].Qty != 3 {
		t.Errorf("optimized shopping = %+v, want one Tritanium line of 3", p.Optimized.Shopping)
	}
}

// TestPlanShoppingExcludesRoot: when optimized buys the finished
// product outright (its price undercuts the build cost), the
// product itself must not appear as a shopping line, the buy
// verdict lives in the header, and the Avatar is not an input to
// its own build. The bought cost still accrues to the money
// totals; only the aggregation skips the root, on both sides of
// the client cross-check.
func TestPlanShoppingExcludesRoot(t *testing.T) {
	prices := planFixturePrices()
	prices[1001] = esi.MarketPrice{TypeID: 1001, AveragePrice: 50}
	res, err := buildplan.Build(planFixtureRecipes(), 1001, buildplan.Input{
		Runs: 1, Prices: prices, Adjusted: planFixtureAdjusted(),
		CostIndex: 0.05,
	})
	if err != nil {
		t.Fatalf("buildPlan: %v", err)
	}
	unitOf := func(id int64) (float64, bool) { return buildplan.UnitPrice(prices, id) }
	p := buildPlanPayload(res, 1001, prices, nil, unitOf, 1, planSlotCount{Mfg: 2, Rx: 1}, nil, planFixtureName, nil)

	b := p.Optimized
	for _, line := range b.Shopping {
		if line.TypeID == 1001 {
			t.Errorf("optimized shopping contains the finished product: %+v", line)
		}
	}
	if len(b.Shopping) != 0 {
		t.Errorf("optimized shopping = %+v, want empty (root bought outright)", b.Shopping)
	}
	// The money still counts the bought hull: 1 x 50.
	if b.Materials != 5000 || b.Bought != 5000 || b.Landed != 5000 {
		t.Errorf("optimized money = %v/%v/%v, want 5000/5000/5000", b.Materials, b.Bought, b.Landed)
	}
	if b.Profit != 0 || !b.ProfKnown {
		t.Errorf("optimized profit = %v known=%v, want 0/true (buying at market)", b.Profit, b.ProfKnown)
	}
	// The verdict says to buy: a zero margin is not a saving, so it
	// must not read "Building saves 0.00 ISK".
	if !b.RootBought || p.Full.RootBought || p.BuyComp.RootBought {
		t.Errorf("rootBought optimized/full/buycomp = %v/%v/%v, want true/false/false", b.RootBought, p.Full.RootBought, p.BuyComp.RootBought)
	}
	if text, cls := planVerdictLine(p); text != "Buy it on the market: building costs more" || cls != "buy" {
		t.Errorf("verdict = %q (%s), want the plain buy line", text, cls)
	}
	// Full build is untouched: the mineral lines stay.
	if len(p.Full.Shopping) != 1 || p.Full.Shopping[0].TypeID != 34 {
		t.Errorf("full shopping = %+v, want the one Tritanium line", p.Full.Shopping)
	}
}

// TestPlanTimeFactorAndSlots: manual values win; the defaults
// degrade honestly without skill data.
func TestPlanTimeFactorAndSlots(t *testing.T) {
	ids := map[string]int64{"Industry": 3380, "Advanced Industry": 3390}
	f, note := planTimeFactor("0.5", ids, plannerScopeData{}, nil)
	if f != 0.5 || note == "" {
		t.Errorf("manual factor = %v %q, want 0.5 + note", f, note)
	}
	f, _ = planTimeFactor("junk", ids, plannerScopeData{}, nil)
	if f != 1 {
		t.Errorf("default factor = %v, want 1 without skills", f)
	}
	f, _ = planTimeFactor("", ids, plannerScopeData{
		Skills: map[int64]map[int64]int{7: {3380: 5, 3390: 4}},
	}, &db.Character{CharacterID: 7})
	want := (1 - 0.04*5) * (1 - 0.03*4)
	if f < want-1e-12 || f > want+1e-12 {
		t.Errorf("skilled factor = %v, want %v", f, want)
	}
	s, _ := planSlots("3", ids, plannerScopeData{}, nil)
	if s != 3 {
		t.Errorf("manual slots = %d, want 3", s)
	}
	s, _ = planSlots("", map[string]int64{}, plannerScopeData{}, nil)
	if s != 1 {
		t.Errorf("default slots = %d, want 1 without skills", s)
	}
}

// TestPlanSkillsAreOneCharacters: job slots and time skills are per
// character in game. Two characters who each trained half of a
// pair must not add up to someone who trained both.
func TestPlanSkillsAreOneCharacters(t *testing.T) {
	timeIDs := map[string]int64{"Industry": 3380, "Advanced Industry": 3390}
	slotIDs := map[string]int64{"Mass Production": 3387, "Advanced Mass Production": 24625}
	ann := db.Character{CharacterID: 7, Name: "Ann"}
	bob := db.Character{CharacterID: 8, Name: "Bob"}
	data := plannerScopeData{Skills: map[int64]map[int64]int{
		7: {3380: 5, 3387: 5},  // Ann: Industry V, Mass Production V
		8: {3390: 5, 24625: 4}, // Bob: Advanced Industry V, Advanced Mass Production IV
	}}

	// Ann owns the plan: her Industry V alone (0.80), her six slots.
	// The blend this replaces gave 0.80 x 0.85 = 0.68 and ten slots.
	f, note := planTimeFactor("", timeIDs, data, &ann)
	if f < 0.8-1e-12 || f > 0.8+1e-12 {
		t.Errorf("Ann's time factor = %v, want 0.8 (her Industry V only)", f)
	}
	if !strings.Contains(note, "Ann") {
		t.Errorf("time note %q does not name the character", note)
	}
	s, note := planSlots("", slotIDs, data, &ann)
	if s != 6 {
		t.Errorf("Ann's slots = %d, want 6 (1 + her Mass Production V)", s)
	}
	if !strings.Contains(note, "Ann") {
		t.Errorf("slots note %q does not name the character", note)
	}
	// Bob owns it: Advanced Industry V alone (0.85), five slots.
	f, _ = planTimeFactor("", timeIDs, data, &bob)
	if f < 0.85-1e-12 || f > 0.85+1e-12 {
		t.Errorf("Bob's time factor = %v, want 0.85", f)
	}
	if s, _ = planSlots("", slotIDs, data, &bob); s != 5 {
		t.Errorf("Bob's slots = %d, want 5 (1 + his Advanced Mass Production IV)", s)
	}

	// The owner: the acting character when in the scope, else the
	// scope's first; a plan that spans characters says so.
	both := []db.Character{ann, bob}
	if o := planOwner(both, 8); o == nil || o.CharacterID != 8 {
		t.Errorf("owner with Bob acting = %+v, want Bob", o)
	}
	if o := planOwner(both, 99); o == nil || o.CharacterID != 7 {
		t.Errorf("owner with an outsider acting = %+v, want the first of the scope", o)
	}
	if o := planOwner(nil, 7); o != nil {
		t.Errorf("owner of an empty scope = %+v, want none", o)
	}
	if got := planOwnerNote(&ann, both); !strings.Contains(got, "Ann") || !strings.Contains(got, "2 characters") {
		t.Errorf("spanning note = %q, want the owner and the pooled count", got)
	}
	if got := planOwnerNote(&ann, []db.Character{ann}); got != "" {
		t.Errorf("one-character note = %q, want none", got)
	}
}

// TestPlanPayloadOrigins: leaf origins ride the payload, a PI
// commodity by name (tier from the PI planner's own table), a
// reaction product by SDE group, ordinary minerals unclassified,
// buildable nodes unclassified.
func TestPlanPayloadOrigins(t *testing.T) {
	res, err := buildplan.Build(planFixtureRecipes(), 1001, buildplan.Input{
		Runs: 1, Prices: planFixturePrices(),
		Adjusted: planFixtureAdjusted(), CostIndex: 0.05,
	})
	if err != nil {
		t.Fatalf("buildPlan: %v", err)
	}
	unitOf := func(id int64) (float64, bool) { return buildplan.UnitPrice(planFixturePrices(), id) }
	nameOf := func(id int64) string {
		if id == 34 {
			return "Biocells" // a PI commodity name
		}
		return planFixtureName(id)
	}
	originOf := planOriginClassifier(map[int64]string{1002: "Composite"})
	p := buildPlanPayload(res, 1001, planFixturePrices(), nil, unitOf, 1, planSlotCount{Mfg: 2, Rx: 1}, nil, nameOf, originOf)
	var mineral, comp *planNodeDTO
	for _, k := range p.Root.Kids {
		switch k.ID {
		case 34:
			mineral = k
		case 1002:
			comp = k
		}
	}
	if mineral == nil || comp == nil {
		t.Fatalf("fixture kids missing: %v", p.Root.Kids)
	}
	if mineral.Origin != "pi" || mineral.OriginTier == "" {
		t.Errorf("mineral-named-Biocells origin = %q/%q, want pi/<tier>", mineral.Origin, mineral.OriginTier)
	}
	if comp.Origin != "" {
		t.Errorf("buildable component origin = %q, want empty (it has a blueprint)", comp.Origin)
	}
	// The same classifier marks the component when it appears as
	// an unbuildable leaf: covered by classifying its group
	// directly.
	if o, _ := originOf(1002, "Type 1002"); o != "reaction" {
		t.Errorf("Advanced Materials origin = %q, want reaction", o)
	}
	if o, _ := originOf(34, "Tritanium"); o != "" {
		t.Errorf("plain mineral origin = %q, want empty", o)
	}
}

// TestPlanPayloadBookWalkCostParity verifies that for multi-run builds walking
// multiple sell price tiers, Cost Summary Materials strictly equals the Buy
// List sum(Shopping[i].Cost) down to the cent across all presets.
func TestPlanPayloadBookWalkCostParity(t *testing.T) {
	res, err := buildplan.Build(planFixtureRecipes(), 1001, buildplan.Input{
		Runs: 10, Prices: planFixturePrices(),
		Adjusted: planFixtureAdjusted(), CostIndex: 0.05,
	})
	if err != nil {
		t.Fatalf("buildPlan: %v", err)
	}
	unitOf := func(id int64) (float64, bool) { return buildplan.UnitPrice(planFixturePrices(), id) }
	// Multi-tier sell depth for type 34 (need 150 units across root + component)
	// and type 1002 (need 10 units if bought): forces walking across multiple
	// price tiers so flat unit*qty would disagree with the buy list.
	depth := map[int64][][2]int64{
		34: {
			{1000, 40},  // 40 @ 10.00 ISK
			{1200, 60},  // 60 @ 12.00 ISK
			{1500, 200}, // remaining @ 15.00 ISK
		},
		1002: {
			{48000, 4},  // 4 @ 480.00 ISK
			{55000, 10}, // remaining @ 550.00 ISK
		},
	}
	p := buildPlanPayload(res, 1001, planFixturePrices(), depth, unitOf, 1, planSlotCount{Mfg: 2, Rx: 1}, nil, planFixtureName, nil)

	checkPreset := func(name string, pr planPresetTotals) {
		t.Helper()
		var shopSum int64
		for _, line := range pr.Shopping {
			shopSum += line.Cost
		}
		if pr.Materials != shopSum {
			t.Errorf("%s: Cost Summary Materials = %d cents, Buy List sum = %d cents (must match strictly)", name, pr.Materials, shopSum)
		}
		if pr.Bought+pr.Built != pr.Materials {
			t.Errorf("%s: Bought(%d) + Built(%d) != Materials(%d)", name, pr.Bought, pr.Built, pr.Materials)
		}
		if pr.Landed != pr.Materials+pr.Fees {
			t.Errorf("%s: Landed(%d) != Materials(%d) + Fees(%d)", name, pr.Landed, pr.Materials, pr.Fees)
		}
	}

	// Expected full/optimized cost for 150 units of type 34:
	// 40*1000 + 60*1200 + 50*1500 = 40000 + 72000 + 75000 = 187000 cents.
	if p.Full.Materials != 187000 {
		t.Fatalf("Full.Materials = %d, want 187000 (walked across 3 sell tiers)", p.Full.Materials)
	}
	checkPreset("Full", p.Full)
	checkPreset("Optimized", p.Optimized)
	checkPreset("BuyComp", p.BuyComp)
}
