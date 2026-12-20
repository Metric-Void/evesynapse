package pipeline

import (
	"fmt"
	"math"
	"math/big"
)

// UnrefinedRecipe is one alternate (unrefined) reaction formula together with
// the stored reprocessing yield used to turn its intermediate output into the
// normal reaction product and any secondary outputs. RawInputs remain the
// formula's full, unnetted inputs; recovered byproducts never reduce them.
type UnrefinedRecipe struct {
	Entry      ReactionCatalogEntry
	ScrapYield float64
}

// UnrefinedBatch is one actual whole-run reaction batch. RawQuantity is the
// total intermediate produced by Runs formula runs before reprocessing;
// Remainder is the intermediate portion that could not be converted. Output
// is the normal product yield and Byproducts contains every other converted
// output. A single-output formula leaves Byproducts empty.
type UnrefinedBatch struct {
	Pair        ReactionPair
	ScrapYield  float64
	Runs        int64
	RawQuantity int64
	Remainder   int64
	Output      int64
	Byproducts  []Ingredient
}

func (r UnrefinedRecipe) prepare() (primaryIndex int, primaryPerPortion, num, den int64, err error) {
	pair := r.Entry.Pair
	if pair.ProductID <= 0 || pair.RawProductID <= 0 || pair.RawOutput <= 0 || pair.RawPortionSize <= 0 {
		return 0, 0, 0, 0, fmt.Errorf("invalid unrefined reaction pair")
	}
	if len(r.Entry.RawOutputs) == 0 {
		return 0, 0, 0, 0, fmt.Errorf("unrefined reaction has no reprocessing outputs")
	}
	seen := make(map[int64]bool, len(r.Entry.RawOutputs))
	primaryIndex = -1
	for i, out := range r.Entry.RawOutputs {
		if out.TypeID <= 0 || out.Quantity <= 0 {
			return 0, 0, 0, 0, fmt.Errorf("invalid unrefined reprocessing output %d", out.TypeID)
		}
		if seen[out.TypeID] {
			return 0, 0, 0, 0, fmt.Errorf("duplicate unrefined reprocessing output %d", out.TypeID)
		}
		seen[out.TypeID] = true
		if out.TypeID == pair.ProductID {
			if primaryIndex != -1 {
				return 0, 0, 0, 0, fmt.Errorf("duplicate unrefined primary output %d", out.TypeID)
			}
			primaryIndex = i
			primaryPerPortion = out.Quantity
		}
	}
	if primaryIndex < 0 {
		return 0, 0, 0, 0, fmt.Errorf("unrefined reaction is missing its normal product output %d", pair.ProductID)
	}
	num, den, err = yieldFraction(r.ScrapYield)
	if err != nil {
		return 0, 0, 0, 0, fmt.Errorf("invalid unrefined scrap yield")
	}
	return primaryIndex, primaryPerPortion, num, den, nil
}

// ForRuns calculates the yields of an actual number of whole formula runs.
// Zero runs are valid and describe an empty cumulative slot output.
func (r UnrefinedRecipe) ForRuns(runs int64) (UnrefinedBatch, error) {
	if runs < 0 {
		return UnrefinedBatch{}, fmt.Errorf("invalid unrefined run count")
	}
	primaryIndex, _, num, den, err := r.prepare()
	if err != nil {
		return UnrefinedBatch{}, err
	}
	if runs > math.MaxInt64/r.Entry.Pair.RawOutput {
		return UnrefinedBatch{}, fmt.Errorf("unrefined raw quantity overflow")
	}
	rawQuantity := runs * r.Entry.Pair.RawOutput
	outputs, remainder, err := Convert(Conversion{
		InputType:   r.Entry.Pair.RawProductID,
		PortionSize: r.Entry.Pair.RawPortionSize,
		Outputs:     r.Entry.RawOutputs,
	}, rawQuantity, num, den)
	if err != nil {
		return UnrefinedBatch{}, err
	}
	batch := UnrefinedBatch{
		Pair:        r.Entry.Pair,
		ScrapYield:  r.ScrapYield,
		Runs:        runs,
		RawQuantity: rawQuantity,
		Remainder:   remainder,
	}
	for i, out := range outputs {
		if i == primaryIndex {
			batch.Output = out.Quantity
			continue
		}
		batch.Byproducts = append(batch.Byproducts, out)
	}
	return batch, nil
}

// ForDemand finds the smallest whole reaction run count whose complete-portion
// reprocessing yield covers quantity. It uses exact integer inequalities and
// then computes the actual batch with checked arithmetic.
func (r UnrefinedRecipe) ForDemand(quantity int64) (UnrefinedBatch, error) {
	if quantity < 0 {
		return UnrefinedBatch{}, fmt.Errorf("invalid unrefined demand")
	}
	_, primaryPerPortion, num, den, err := r.prepare()
	if err != nil {
		return UnrefinedBatch{}, err
	}
	if quantity == 0 {
		return r.ForRuns(0)
	}
	if num == 0 {
		return UnrefinedBatch{}, fmt.Errorf("zero yield cannot satisfy unrefined demand")
	}
	// floor(portions * primaryPerPortion * num / den) >= quantity
	// <=> portions >= ceil(quantity * den / (primaryPerPortion * num)).
	target := new(big.Int).Mul(big.NewInt(quantity), big.NewInt(den))
	perPortion := new(big.Int).Mul(big.NewInt(primaryPerPortion), big.NewInt(num))
	requiredPortions := ceilDivBig(target, perPortion)
	// floor(runs * rawOutput / portionSize) >= requiredPortions
	// <=> runs >= ceil(requiredPortions * portionSize / rawOutput).
	runsNumerator := new(big.Int).Mul(requiredPortions, big.NewInt(r.Entry.Pair.RawPortionSize))
	runs := ceilDivBig(runsNumerator, big.NewInt(r.Entry.Pair.RawOutput))
	if !runs.IsInt64() {
		return UnrefinedBatch{}, fmt.Errorf("unrefined run count overflow")
	}
	return r.ForRuns(runs.Int64())
}

func ceilDivBig(numerator, denominator *big.Int) *big.Int {
	quotient, remainder := new(big.Int).QuoRem(numerator, denominator, new(big.Int))
	if remainder.Sign() > 0 {
		quotient.Add(quotient, big.NewInt(1))
	}
	return quotient
}
