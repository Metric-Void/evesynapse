package pipeline

import (
	"math"
	"math/big"
	"testing"
)

func referenceScaledQuantity(base, runs, remainingPercent int64, factor float64) (int64, error) {
	factor = normalizedFactor(factor)
	rat, err := factorRat(factor)
	if err != nil {
		return 0, err
	}
	quantity, err := scaledRound2CeilBig(base, runs, remainingPercent, rat)
	if err != nil {
		return 0, err
	}
	if quantity < runs {
		quantity = runs
	}
	return quantity, nil
}

func TestFastMaterialArithmeticMatchesBigPath(t *testing.T) {
	factors := []float64{
		1, 0.5, 0.1, 0.9702, 0.970001, 0.9999, 0.3333333333333333,
		1e-10, 1e-20, 1e20, math.SmallestNonzeroFloat64, math.MaxFloat64,
	}
	bases := []int64{1, 2, 5, 10, 100, 1000, 32000, 1 << 40, math.MaxInt64 / 1000, math.MaxInt64}
	runs := []int64{1, 2, 3, 5, 14, 1000, math.MaxInt64 / 2}
	rems := []int64{1, 50, 90, 100}
	for _, base := range bases {
		for _, run := range runs {
			for _, remaining := range rems {
				for _, factor := range factors {
					got, gotErr := scaledQuantity(base, run, remaining, factor)
					want, wantErr := referenceScaledQuantity(base, run, remaining, factor)
					if (gotErr == nil) != (wantErr == nil) || got != want {
						t.Fatalf("scaledQuantity(%d,%d,%d,%g) = %d,%v; want %d,%v",
							base, run, remaining, factor, got, gotErr, want, wantErr)
					}
				}
			}
		}
	}
}

func TestFastTimeArithmeticMatchesBigPath(t *testing.T) {
	factors := []float64{
		1, 0.85, 0.7, 0.9702, 0.3333333333333333,
		1e-20, 1e20, math.SmallestNonzeroFloat64, math.MaxFloat64,
	}
	bases := []int64{0, 1, 600, 5000, 10800, math.MaxInt64 / 1000, math.MaxInt64}
	runs := []int64{1, 2, 14, 1000, math.MaxInt64 / 2}
	tes := []int64{0, 10, 20}
	for _, base := range bases {
		for _, run := range runs {
			for _, te := range tes {
				for _, factor := range factors {
					got, gotErr := timeQuantity(base, run, te, factor)
					normalized := normalizedFactor(factor)
					rat, err := factorRat(normalized)
					if err != nil {
						t.Fatalf("factorRat(%g): %v", factor, err)
					}
					want, wantErr := scaledRound2CeilBig(base, run, 100-te, rat)
					if (gotErr == nil) != (wantErr == nil) || got != want {
						t.Fatalf("timeQuantity(%d,%d,%d,%g) = %d,%v; want %d,%v",
							base, run, te, factor, got, gotErr, want, wantErr)
					}
				}
			}
		}
	}
}

func TestMaterialForLineFastPathMatchesBig(t *testing.T) {
	cases := [][4]int64{
		{1, 1, 1, 1},
		{5, 2, 9, 10},
		{1000, 1, 9702, 10000},
		{math.MaxInt64 / 1000, 3, 9999, 10000},
		{math.MaxInt64, 2, 1, 1},
		{math.MaxInt64, math.MaxInt64, math.MaxInt64, math.MaxInt64},
	}
	for _, tc := range cases {
		base, runs, num, den := tc[0], tc[1], tc[2], tc[3]
		got, gotErr := MaterialForLine(base, runs, num, den)
		rat := new(big.Rat).SetFrac(big.NewInt(num), big.NewInt(den))
		want, wantErr := scaledRound2CeilBig(base, runs, 100, rat)
		if wantErr == nil && want < runs {
			want = runs
		}
		if (gotErr == nil) != (wantErr == nil) || got != want {
			t.Fatalf("MaterialForLine(%d,%d,%d,%d) = %d,%v; want %d,%v",
				base, runs, num, den, got, gotErr, want, wantErr)
		}
	}
}

func TestScaledRound2CeilWideRationalFallback(t *testing.T) {
	wide, ok := new(big.Int).SetString("18446744073709551617", 10)
	if !ok {
		t.Fatal("bad wide integer")
	}
	rat := new(big.Rat).SetFrac(wide, wide)
	got, err := scaledRound2Ceil(5, 2, 90, rat)
	if err != nil || got != 9 {
		t.Fatalf("wide rational = %d, %v; want 9", got, err)
	}
}

func TestDecimalFactorUint64RejectsOverwideText(t *testing.T) {
	if num, den, ok := decimalFactorUint64(0.9702); !ok || num != 9702 || den != 10000 {
		t.Fatalf("decimalFactorUint64(0.9702) = %d/%d, %v", num, den, ok)
	}
	if _, _, ok := decimalFactorUint64(math.SmallestNonzeroFloat64); ok {
		t.Fatal("overwide decimal factor accepted by uint64 parser")
	}
}
