package pipeline

import (
	"fmt"
	"math"
	"math/big"
	"strconv"
)

// MaterialForLine follows the same per-line round-to-two-then-ceil rule as
// production planning and reactionplan.Quantity: the rational factor already
// combines the applicable ME and facility assumptions, and a base-1 material
// never falls below one unit per run.
func MaterialForLine(base, runs, factorNumerator, factorDenominator int64) (int64, error) {
	if base <= 0 || runs <= 0 || factorNumerator <= 0 || factorDenominator <= 0 {
		return 0, fmt.Errorf("invalid material calculation")
	}
	rat := new(big.Rat).SetFrac(big.NewInt(factorNumerator), big.NewInt(factorDenominator))
	quantity, err := scaledRound2Ceil(base, runs, 100, rat)
	if err != nil {
		return 0, fmt.Errorf("material quantity overflow")
	}
	if quantity < runs {
		quantity = runs
	}
	return quantity, nil
}

func normalizedFactor(factor float64) float64 {
	if math.IsNaN(factor) || math.IsInf(factor, 0) || factor <= 0 {
		return 1
	}
	return factor
}

func factorRat(factor float64) (*big.Rat, error) {
	if math.IsNaN(factor) || math.IsInf(factor, 0) || factor <= 0 {
		return nil, fmt.Errorf("invalid factor")
	}
	text := strconv.FormatFloat(factor, 'f', -1, 64)
	rat, ok := new(big.Rat).SetString(text)
	if !ok {
		return nil, fmt.Errorf("invalid factor")
	}
	return rat, nil
}

// scaledRound2Ceil computes ceil(round2(base x runs x (remainingPercent/100)
// x factor)) using exact rational arithmetic. The rounding half is away from
// zero for non-negative products, matching reactionplan.round2.
func scaledRound2Ceil(base, runs, remainingPercent int64, rat *big.Rat) (int64, error) {
	if base <= 0 || runs <= 0 || remainingPercent <= 0 || remainingPercent > 100 || rat == nil || rat.Sign() <= 0 {
		return 0, fmt.Errorf("invalid quantity calculation")
	}
	numerator := new(big.Int).Mul(big.NewInt(base), big.NewInt(runs))
	numerator.Mul(numerator, big.NewInt(remainingPercent))
	numerator.Mul(numerator, rat.Num())
	denominator := new(big.Int).Mul(big.NewInt(100), rat.Denom())
	// round2(value) = round(value * 100) / 100.
	scaled := new(big.Int).Mul(numerator, big.NewInt(100))
	rounded, remainder := new(big.Int), new(big.Int)
	rounded.QuoRem(scaled, denominator, remainder)
	if new(big.Int).Lsh(remainder, 1).Cmp(denominator) >= 0 {
		rounded.Add(rounded, big.NewInt(1))
	}
	// ceil(rounded/100) for a non-negative value.
	rounded.Add(rounded, big.NewInt(99))
	rounded.Quo(rounded, big.NewInt(100))
	if !rounded.IsInt64() {
		return 0, fmt.Errorf("quantity overflow")
	}
	return rounded.Int64(), nil
}

// scaledQuantity applies the game's per-line exponents with exact rational
// arithmetic: base x runs x (remainingPercent/100) x factor, rounded to two
// decimal places and then rounded up. Material quantities never fall below one
// per run, matching reactionplan.Quantity and the blueprint one-per-run floor.
func scaledQuantity(base, runs, remainingPercent int64, factor float64) (int64, error) {
	if base <= 0 || runs <= 0 || remainingPercent <= 0 || remainingPercent > 100 {
		return 0, fmt.Errorf("invalid quantity calculation")
	}
	rat, err := factorRat(normalizedFactor(factor))
	if err != nil {
		return 0, err
	}
	quantity, err := scaledRound2Ceil(base, runs, remainingPercent, rat)
	if err != nil {
		return 0, fmt.Errorf("quantity overflow")
	}
	if quantity < runs {
		quantity = runs
	}
	return quantity, nil
}

func materialQuantity(base, runs, me int64, materialFactor float64) (int64, error) {
	if me < 0 || me > 10 {
		return 0, fmt.Errorf("invalid material efficiency")
	}
	return scaledQuantity(base, runs, 100-me, materialFactor)
}

func timeQuantity(baseSeconds, runs, te int64, timeFactor float64) (int64, error) {
	if baseSeconds < 0 || runs <= 0 || te < 0 || te > 20 {
		return 0, fmt.Errorf("invalid line time")
	}
	if baseSeconds == 0 {
		return 0, nil
	}
	rat, err := factorRat(normalizedFactor(timeFactor))
	if err != nil {
		return 0, err
	}
	seconds, err := scaledRound2Ceil(baseSeconds, runs, 100-te, rat)
	if err != nil {
		return 0, fmt.Errorf("line time overflow")
	}
	return seconds, nil
}
