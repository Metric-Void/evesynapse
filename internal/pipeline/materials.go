package pipeline

import (
	"fmt"
	"math"
	"math/big"
	"math/bits"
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
	quantity, ok := scaledRound2CeilFast(base, runs, 100, uint64(factorNumerator), uint64(factorDenominator))
	if !ok {
		rat := new(big.Rat).SetFrac(big.NewInt(factorNumerator), big.NewInt(factorDenominator))
		var err error
		quantity, err = scaledRound2CeilBig(base, runs, 100, rat)
		if err != nil {
			return 0, fmt.Errorf("material quantity overflow")
		}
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

// decimalFactorUint64 parses the exact decimal text used by factorRat into
// uint64 numerator and denominator when both fit. The rational value is
// identical; the fast path only avoids arbitrary-precision allocations.
func decimalFactorUint64(factor float64) (uint64, uint64, bool) {
	var buf [64]byte
	text := strconv.AppendFloat(buf[:0], factor, 'f', -1, 64)
	var num uint64
	var fracDigits int
	seenDot := false
	for _, c := range text {
		switch {
		case c == '.':
			if seenDot {
				return 0, 0, false
			}
			seenDot = true
		case c >= '0' && c <= '9':
			digit := uint64(c - '0')
			if num > (math.MaxUint64-digit)/10 {
				return 0, 0, false
			}
			num = num*10 + digit
			if seenDot {
				fracDigits++
			}
		default:
			return 0, 0, false
		}
	}
	if num == 0 || fracDigits > 19 {
		return 0, 0, false
	}
	den := uint64(1)
	for i := 0; i < fracDigits; i++ {
		den *= 10
	}
	return num, den, true
}

// scaledRound2CeilFast computes ceil(round2(base x runs x
// (remainingPercent/100) x num/den)) exactly when every intermediate product
// fits in 128 bits and the pre-ceil integer fits in 64 bits. Returning false
// leaves the exact arbitrary-precision fallback to preserve overflow errors
// and wide rational inputs.
func scaledRound2CeilFast(base, runs, remainingPercent int64, num, den uint64) (int64, bool) {
	if base <= 0 || runs <= 0 || remainingPercent <= 0 || remainingPercent > 100 || num == 0 || den == 0 {
		return 0, false
	}
	hi, lo := uint64(0), uint64(1)
	for _, factor := range [4]uint64{uint64(base), uint64(runs), uint64(remainingPercent), num} {
		productHi, productLo := bits.Mul64(lo, factor)
		highHi, highLo := bits.Mul64(hi, factor)
		if highHi != 0 {
			return 0, false
		}
		nextHi, addCarry := bits.Add64(productHi, highLo, 0)
		if addCarry != 0 {
			return 0, false
		}
		hi, lo = nextHi, productLo
	}
	if hi >= den {
		return 0, false
	}
	rounded, remainder := bits.Div64(hi, lo, den)
	// round2(value) = round(value * 100) / 100: half away from zero.
	if remainder >= den-remainder {
		if rounded == math.MaxUint64 {
			return 0, false
		}
		rounded++
	}
	if rounded > math.MaxUint64-99 {
		return 0, false
	}
	// ceil(rounded/100) for a non-negative value.
	rounded += 99
	rounded /= 100
	if rounded > math.MaxInt64 {
		return 0, false
	}
	return int64(rounded), true
}

// scaledRound2Ceil computes ceil(round2(base x runs x (remainingPercent/100)
// x factor)) using exact rational arithmetic. The rounding half is away from
// zero for non-negative products, matching reactionplan.round2.
func scaledRound2Ceil(base, runs, remainingPercent int64, rat *big.Rat) (int64, error) {
	if base <= 0 || runs <= 0 || remainingPercent <= 0 || remainingPercent > 100 || rat == nil || rat.Sign() <= 0 {
		return 0, fmt.Errorf("invalid quantity calculation")
	}
	if rat.Num().IsUint64() && rat.Denom().IsUint64() {
		if quantity, ok := scaledRound2CeilFast(base, runs, remainingPercent, rat.Num().Uint64(), rat.Denom().Uint64()); ok {
			return quantity, nil
		}
	}
	return scaledRound2CeilBig(base, runs, remainingPercent, rat)
}

func scaledRound2CeilBig(base, runs, remainingPercent int64, rat *big.Rat) (int64, error) {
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
	factor = normalizedFactor(factor)
	if num, den, ok := decimalFactorUint64(factor); ok {
		if quantity, ok := scaledRound2CeilFast(base, runs, remainingPercent, num, den); ok {
			if quantity < runs {
				quantity = runs
			}
			return quantity, nil
		}
	}
	rat, err := factorRat(factor)
	if err != nil {
		return 0, err
	}
	quantity, err := scaledRound2CeilBig(base, runs, remainingPercent, rat)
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
	timeFactor = normalizedFactor(timeFactor)
	if num, den, ok := decimalFactorUint64(timeFactor); ok {
		if seconds, ok := scaledRound2CeilFast(baseSeconds, runs, 100-te, num, den); ok {
			return seconds, nil
		}
	}
	rat, err := factorRat(timeFactor)
	if err != nil {
		return 0, err
	}
	seconds, err := scaledRound2CeilBig(baseSeconds, runs, 100-te, rat)
	if err != nil {
		return 0, fmt.Errorf("line time overflow")
	}
	return seconds, nil
}
