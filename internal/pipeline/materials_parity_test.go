package pipeline

import (
	"math"
	"math/big"
	"testing"

	"evesynapse/internal/reactionplan"
)

func TestMaterialAndTimeParityWithReactionPlan(t *testing.T) {
	bases := []int64{1, 2, 5, 10, 100, 1000, 32000}
	runs := []int64{1, 2, 3, 5, 10}
	factors := []float64{
		0.9702, 0.99, 0.85, 0.7, 0.976, 0.9999, 0.0001,
		0.970025, 0.97005, 0.9001, 0.0999, 0.3333333333333333,
	}
	for _, base := range bases {
		for _, run := range runs {
			for _, factor := range factors {
				wantQty := reactionplan.Quantity(base, run, factor)
				gotQty, err := materialQuantity(base, run, 0, factor)
				if err != nil || gotQty != wantQty {
					t.Fatalf("material parity base=%d runs=%d factor=%g: got %d err %v want %d",
						base, run, factor, gotQty, err, wantQty)
				}
				wantSeconds := reactionplan.Seconds(base, run, factor)
				gotSeconds, err := timeQuantity(base, run, 0, factor)
				if err != nil || gotSeconds != wantSeconds {
					t.Fatalf("time parity base=%d runs=%d factor=%g: got %d err %v want %d",
						base, run, factor, gotSeconds, err, wantSeconds)
				}
			}
		}
	}
}

func TestReactionPlanBoundaryParity(t *testing.T) {
	tataraNull := reactionplan.Facility{
		Hull: reactionplan.TataraTypeID, MERig: reactionplan.RigT2,
		TERig: reactionplan.RigT2, Band: reactionplan.Null,
	}
	material := tataraNull.MaterialFactor()
	timeFactor := tataraNull.TimeFactor(5)
	for _, base := range []int64{1, 100, 400} {
		for _, run := range []int64{1, 2, 14} {
			if got, want := mustMaterial(t, base, run, 0, material), reactionplan.Quantity(base, run, material); got != want {
				t.Fatalf("tatara material parity base=%d runs=%d: got %d want %d", base, run, got, want)
			}
			if got, want := mustTime(t, 10800, run, 0, timeFactor), reactionplan.Seconds(10800, run, timeFactor); got != want {
				t.Fatalf("tatara time parity runs=%d: got %d want %d", run, got, want)
			}
		}
	}
	if got, err := materialQuantity(100, 1, 0, 0.98); err != nil || got != 98 {
		t.Fatalf("0.98 material noise boundary = %d, %v", got, err)
	}
	if got, err := materialQuantity(1, 3, 0, 0.5); err != nil || got != 3 {
		t.Fatalf("one-per-run boundary = %d, %v", got, err)
	}
	if got, err := timeQuantity(10800, 14, 0, timeFactor); err != nil || got != 66770 {
		t.Fatalf("23h split job seconds = %d, %v; want 66770", got, err)
	}
}

func mustMaterial(t *testing.T, base, runs, me int64, factor float64) int64 {
	t.Helper()
	got, err := materialQuantity(base, runs, me, factor)
	if err != nil {
		t.Fatalf("materialQuantity(%d,%d,%d,%g): %v", base, runs, me, factor, err)
	}
	return got
}

func mustTime(t *testing.T, base, runs, te int64, factor float64) int64 {
	t.Helper()
	got, err := timeQuantity(base, runs, te, factor)
	if err != nil {
		t.Fatalf("timeQuantity(%d,%d,%d,%g): %v", base, runs, te, factor, err)
	}
	return got
}

func TestFittedMaterialAndTimeParityWithReactionPlan(t *testing.T) {
	sites := []float64{1, 0.99, 0.9702, 0.85, 0.7, 0.976}
	for _, site := range sites {
		for _, me := range []int64{0, 5, 10} {
			combined := float64(100-me) / 100 * site
			for _, base := range []int64{1, 5, 100, 1000} {
				for _, run := range []int64{1, 2, 5} {
					want := reactionplan.Quantity(base, run, combined)
					got, err := materialQuantity(base, run, me, site)
					if err != nil || got != want {
						t.Fatalf("fitted material parity base=%d runs=%d me=%d site=%g: got %d err %v want %d (combined %.17g)",
							base, run, me, site, got, err, want, combined)
					}
				}
			}
		}
		for _, te := range []int64{0, 10, 20} {
			combined := float64(100-te) / 100 * site
			for _, base := range []int64{1000, 3600, 5000} {
				for _, run := range []int64{1, 2, 5} {
					want := reactionplan.Seconds(base, run, combined)
					got, err := timeQuantity(base, run, te, site)
					if err != nil || got != want {
						t.Fatalf("fitted time parity base=%d runs=%d te=%d site=%g: got %d err %v want %d (combined %.17g)",
							base, run, te, site, got, err, want, combined)
					}
				}
			}
		}
	}
}

func TestScaledRound2CeilBoundaries(t *testing.T) {
	tests := []struct {
		base, runs, remaining int64
		factor                string
		want                  int64
	}{
		{1000, 1, 100, "9702/10000", 971},     // 970.2 -> ceil 971
		{1000, 1, 100, "970001/1000000", 970}, // 970.001 round2 970.00 ceil 970
		{100, 1, 100, "97005/100000", 98},     // 97.005 half-up -> 97.01 ceil 98
		{5, 2, 90, "1/1", 9},                  // 5*2*0.9 = 9
		{5, 1, 90, "1/1", 5},                  // 4.5 -> 5
		{1, 50, 10, "1/1", 5},                 // raw scaled before material floor
	}
	for _, tc := range tests {
		rat, ok := new(big.Rat).SetString(tc.factor)
		if !ok {
			t.Fatalf("bad factor %q", tc.factor)
		}
		got, err := scaledRound2Ceil(tc.base, tc.runs, tc.remaining, rat)
		if err != nil || got != tc.want {
			t.Fatalf("scaledRound2Ceil(%d,%d,%d,%s) = %d, %v; want %d",
				tc.base, tc.runs, tc.remaining, tc.factor, got, err, tc.want)
		}
	}
	if _, err := scaledRound2Ceil(math.MaxInt64, 2, 100, big.NewRat(1, 1)); err == nil {
		t.Fatal("overflow accepted")
	}
	if got, err := materialQuantity(1, 50, 0, 0.1); err != nil || got != 50 {
		t.Fatalf("one-per-run material floor = %d, %v; want 50", got, err)
	}
}
