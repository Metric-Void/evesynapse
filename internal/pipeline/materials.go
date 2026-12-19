package pipeline

import (
	"fmt"
	"math/big"
)

// MaterialForLine follows CEVE ProfitHelper.getDataSourceByBlueprint:
// one-per-run inputs remain one per run; other inputs round up once per line.
// The rational factor must already combine the applicable ME and facility
// assumptions. A minimum of one unit per run is enforced even for unusually
// low factors; game-specific round-to-two behavior remains unverified.
func MaterialForLine(base, runs, factorNumerator, factorDenominator int64) (int64, error) {
	if base <= 0 || runs <= 0 || factorNumerator <= 0 || factorDenominator <= 0 {
		return 0, fmt.Errorf("invalid material calculation")
	}
	if base == 1 {
		return runs, nil
	}
	numerator := new(big.Int).Mul(big.NewInt(base), big.NewInt(runs))
	numerator.Mul(numerator, big.NewInt(factorNumerator))
	denominator := big.NewInt(factorDenominator)
	quotient, remainder := new(big.Int), new(big.Int)
	quotient.QuoRem(numerator, denominator, remainder)
	if remainder.Sign() > 0 {
		quotient.Add(quotient, big.NewInt(1))
	}
	if !quotient.IsInt64() {
		return 0, fmt.Errorf("material quantity overflow")
	}
	quantity := quotient.Int64()
	if quantity < runs {
		quantity = runs
	}
	return quantity, nil
}
