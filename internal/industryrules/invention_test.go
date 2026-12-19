package industryrules

import (
	"math"
	"testing"
)

func TestEstimateInventionIsAnExpectation(t *testing.T) {
	got, err := EstimateInvention(InventionInput{RequiredRuns: 1, RunsPerSuccess: 1,
		BaseProbability: .3, DecryptorProbability: 1, ProbabilityMultiplier: 1})
	if err != nil || got.CopiesNeeded != 1 || got.SuggestedAttempts != 4 ||
		math.Abs(got.ExpectedSuccesses-1.2) > 1e-9 || got.MaterialEfficiency != 2 || got.TimeEfficiency != 4 {
		t.Fatalf("estimate %+v %v", got, err)
	}
}

func TestEstimateInventionDecryptorAndInvalidInputs(t *testing.T) {
	got, err := EstimateInvention(InventionInput{RequiredRuns: 5, RunsPerSuccess: 1, DecryptorRunDelta: 1,
		BaseProbability: .4, DecryptorProbability: 1.5, ProbabilityMultiplier: 2, DecryptorMEDelta: -1, DecryptorTEDelta: 2})
	if err != nil || got.RunsPerCopy != 2 || got.CopiesNeeded != 3 || got.Probability != 1 ||
		got.SuggestedAttempts != 3 || got.MaterialEfficiency != 1 || got.TimeEfficiency != 6 {
		t.Fatalf("estimate %+v %v", got, err)
	}
	if _, err := EstimateInvention(InventionInput{RequiredRuns: 1, RunsPerSuccess: 1, BaseProbability: 0}); err == nil {
		t.Fatal("missing probability accepted")
	}
}
