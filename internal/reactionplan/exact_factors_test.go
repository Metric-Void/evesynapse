package reactionplan

import (
	"errors"
	"math"
	"testing"
)

type testProductFactors map[int64]ProductFactor

func (f testProductFactors) FactorForProduct(id int64) (ProductFactor, bool) {
	p, ok := f[id]
	return p, ok
}

// TestExactProductFactorsPerLine pins that exact fitting factors are applied
// per product (never flattened to one tier factor) and that an unresolvable
// intermediate is omitted as bought instead of inheriting legacy tiers.
func TestExactProductFactorsPerLine(t *testing.T) {
	book := Book{
		1: {FormulaTypeID: 11, ProductTypeID: 1, ProductQuantity: 10, TimeSeconds: 100, MaxRuns: 1000, Materials: []Material{{2, 100}, {3, 50}}},
		2: {FormulaTypeID: 12, ProductTypeID: 2, ProductQuantity: 5, TimeSeconds: 200, MaxRuns: 1000, Materials: []Material{{4, 10}}},
		3: {FormulaTypeID: 13, ProductTypeID: 3, ProductQuantity: 1, TimeSeconds: 300, MaxRuns: 1000, Materials: []Material{{5, 1}}},
	}
	factors := testProductFactors{
		1: {Material: 0.9, Time: 0.5},
		2: {Material: 0.5, Time: 1.0},
		// 3 is deliberately absent: the exact fit cannot resolve it.
	}
	opt := Options{
		Facility:       Facility{Hull: TataraTypeID, MERig: RigT2, TERig: RigT2, Band: Null, SCI: 0.05, Tax: 0.01},
		ReactionsLevel: 5,
		ProductFactors: factors,
	}
	p, err := Build(book, 1, 2, opt)
	if err != nil {
		t.Fatal(err)
	}
	root := p.Nodes[1]
	if root.Runs != 2 || len(root.Jobs) != 1 || root.Jobs[0].Seconds != 80 {
		t.Errorf("root exact factors: runs=%d jobs=%+v, want 2 runs/80s", root.Runs, root.Jobs)
	}
	child := p.Nodes[2]
	if child.Formula == nil || child.Need != 180 || child.Runs != 36 {
		t.Errorf("child 2 need/runs = %d/%d formula=%v, want 180/36 reacted", child.Need, child.Runs, child.Formula != nil)
	}
	if child.Jobs[0].Seconds != 5760 {
		t.Errorf("child 2 job seconds = %d, want 5760 (Time 1.0 x Reactions V 0.8)", child.Jobs[0].Seconds)
	}
	if raw := p.Nodes[4]; raw.Need != 180 {
		t.Errorf("raw input 4 need = %d, want 180 (child 2 Material 0.5 x 36 runs)", raw.Need)
	}
	omitted := p.Nodes[3]
	if omitted.Formula != nil || !omitted.Unsupported || omitted.Reactable {
		t.Errorf("unsupported child 3 = %+v, want omitted/bought with Unsupported", omitted)
	}
	if omitted.Need != 90 || omitted.ToBuy != 90 {
		t.Errorf("unsupported child 3 need/to buy = %d/%d, want 90/90", omitted.Need, omitted.ToBuy)
	}
	if p.Nodes[5] != nil {
		t.Error("unsupported child 3's input 5 was discovered as if reacted")
	}

	// A target the exact fit cannot resolve is an explicit error, not a
	// silent legacy-tier estimate.
	if _, err := Build(book, 3, 1, opt); !errors.Is(err, ErrUnsupportedFacility) {
		t.Fatalf("unsupported target error = %v, want ErrUnsupportedFacility", err)
	}

	// Legacy facilities keep their uniform tier factors.
	legacy, err := Build(book, 1, 2, Options{Facility: opt.Facility, ReactionsLevel: 5})
	if err != nil {
		t.Fatal(err)
	}
	wantMat := opt.Facility.MaterialFactor()
	if got := legacy.Nodes[2].Need; got != Quantity(100, 2, wantMat) {
		t.Errorf("legacy child 2 need = %d, want %d", got, Quantity(100, 2, wantMat))
	}
	if legacy.Nodes[3].Unsupported {
		t.Error("legacy facility marked an intermediate unsupported")
	}

	// ScreenWithOptions uses the product's own time factor.
	e := ScreenWithOptions(book[2], opt, Pricing{
		Input: map[int64]float64{4: 1}, Output: map[int64]float64{2: 1},
		Adjusted: map[int64]float64{4: 1}, Volume: map[int64]float64{},
	})
	if e.OutputUnits <= 0 || math.IsNaN(e.ISKPerSlotDay) {
		t.Errorf("screen with exact factors = %+v, want priced output", e)
	}
}
