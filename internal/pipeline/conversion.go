package pipeline

import (
	"fmt"
	"math"
	"math/big"
)

// Conversion is an instantaneous, explicitly enabled transformation. Output
// quantities are per complete input portion, before the yield fraction.
type Conversion struct {
	InputType   int64
	PortionSize int64
	Outputs     []Ingredient
}

// yieldFraction converts a 0..1 yield fraction into an exact rational using
// its shortest decimal representation. This keeps stored decimal settings
// such as 55% exact instead of inheriting binary floating-point error.
func yieldFraction(yield float64) (int64, int64, error) {
	if math.IsNaN(yield) || math.IsInf(yield, 0) || yield < 0 || yield > 1 {
		return 0, 0, fmt.Errorf("invalid yield")
	}
	if yield == 0 {
		return 0, 1, nil
	}
	rat, err := factorRat(yield)
	if err != nil || rat.Sign() < 0 || rat.Num().Cmp(rat.Denom()) > 0 ||
		!rat.Num().IsInt64() || !rat.Denom().IsInt64() {
		return 0, 0, fmt.Errorf("invalid yield")
	}
	return rat.Num().Int64(), rat.Denom().Int64(), nil
}

// Convert calculates whole-portion output without mutating stock. The caller
// must use a site-specific yield and retain all byproducts and locations.
// The returned input remainder has not been converted.
func Convert(c Conversion, quantity, yieldNumerator, yieldDenominator int64) ([]Ingredient, int64, error) {
	if c.InputType <= 0 || c.PortionSize <= 0 || quantity < 0 ||
		yieldNumerator < 0 || yieldDenominator <= 0 || yieldNumerator > yieldDenominator {
		return nil, 0, fmt.Errorf("invalid conversion or yield")
	}
	portions := quantity / c.PortionSize
	outputs := make([]Ingredient, 0, len(c.Outputs))
	seen := make(map[int64]bool, len(c.Outputs))
	for _, out := range c.Outputs {
		if out.TypeID <= 0 || out.Quantity <= 0 || seen[out.TypeID] {
			return nil, 0, fmt.Errorf("invalid conversion output %d", out.TypeID)
		}
		seen[out.TypeID] = true
		if portions > math.MaxInt64/out.Quantity {
			return nil, 0, fmt.Errorf("conversion output overflow for %d", out.TypeID)
		}
		gross := portions * out.Quantity
		qty, err := scaleYield(gross, yieldNumerator, yieldDenominator)
		if err != nil {
			return nil, 0, fmt.Errorf("conversion yield overflow for %d", out.TypeID)
		}
		outputs = append(outputs, Ingredient{TypeID: out.TypeID, Quantity: qty})
	}
	return outputs, quantity % c.PortionSize, nil
}

// scaleYield computes floor(gross * numerator / denominator) with checked
// arithmetic. A large exact-decimal denominator can make remainder*numerator
// exceed int64 even though the divided result fits comfortably; the checked
// big.Int fallback avoids rejecting such valid conversions.
func scaleYield(gross, numerator, denominator int64) (int64, error) {
	if gross < 0 || numerator < 0 || denominator <= 0 || numerator > denominator {
		return 0, fmt.Errorf("invalid yield scaling")
	}
	whole, remainder := gross/denominator, gross%denominator
	if numerator == 0 || remainder == 0 {
		if numerator != 0 && whole > math.MaxInt64/numerator {
			return 0, fmt.Errorf("yield scaling overflow")
		}
		return whole * numerator, nil
	}
	if remainder <= math.MaxInt64/numerator {
		if whole > math.MaxInt64/numerator {
			return 0, fmt.Errorf("yield scaling overflow")
		}
		wholePart := whole * numerator
		remainderPart := (remainder * numerator) / denominator
		if remainderPart > math.MaxInt64-wholePart {
			return 0, fmt.Errorf("yield scaling overflow")
		}
		return wholePart + remainderPart, nil
	}
	total := new(big.Int).Mul(big.NewInt(whole), big.NewInt(numerator))
	remainderPart := new(big.Int).Mul(big.NewInt(remainder), big.NewInt(numerator))
	remainderPart.Quo(remainderPart, big.NewInt(denominator))
	total.Add(total, remainderPart)
	if !total.IsInt64() {
		return 0, fmt.Errorf("yield scaling overflow")
	}
	return total.Int64(), nil
}
