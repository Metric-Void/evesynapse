package pipeline

import (
	"fmt"
	"math"
)

// Conversion is an instantaneous, explicitly enabled transformation. Output
// quantities are per complete input portion, before the yield fraction.
type Conversion struct {
	InputType   int64
	PortionSize int64
	Outputs     []Ingredient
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
		// Split before multiplying the yield numerator to avoid rejecting
		// valid large quantities when the final value still fits in int64.
		whole, rem := gross/yieldDenominator, gross%yieldDenominator
		if rem != 0 && yieldNumerator > math.MaxInt64/rem {
			return nil, 0, fmt.Errorf("conversion yield overflow for %d", out.TypeID)
		}
		qty := whole*yieldNumerator + rem*yieldNumerator/yieldDenominator
		outputs = append(outputs, Ingredient{TypeID: out.TypeID, Quantity: qty})
	}
	return outputs, quantity % c.PortionSize, nil
}
