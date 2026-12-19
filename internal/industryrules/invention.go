package industryrules

import (
	"fmt"
	"math"
)

// InventionInput is an explicitly selected SDE origin and optional decryptor.
// ProbabilityMultiplier includes only the caller's declared skill assumptions.
type InventionInput struct {
	RequiredRuns          int64
	RunsPerSuccess        int64
	DecryptorRunDelta     int64
	BaseProbability       float64
	DecryptorProbability  float64
	ProbabilityMultiplier float64
	DecryptorMEDelta      int64
	DecryptorTEDelta      int64
}

type InventionEstimate struct {
	RunsPerCopy        int64
	CopiesNeeded       int64
	Probability        float64
	ExpectedAttempts   float64
	SuggestedAttempts  int64
	ExpectedSuccesses  float64
	MaterialEfficiency int64
	TimeEfficiency     int64
}

// EstimateInvention is an expectation, not a guarantee. SuggestedAttempts
// rounds the expected attempt count up; actual successes can be fewer.
func EstimateInvention(in InventionInput) (InventionEstimate, error) {
	var out InventionEstimate
	if in.RequiredRuns <= 0 || in.RunsPerSuccess <= 0 ||
		(in.DecryptorRunDelta > 0 && in.RunsPerSuccess > math.MaxInt64-in.DecryptorRunDelta) ||
		(in.DecryptorRunDelta < 0 && in.RunsPerSuccess < math.MinInt64-in.DecryptorRunDelta) ||
		!validFactor(in.BaseProbability) || in.BaseProbability > 1 ||
		!validFactor(in.DecryptorProbability) || !validFactor(in.ProbabilityMultiplier) {
		return out, fmt.Errorf("invalid invention inputs")
	}
	out.RunsPerCopy = in.RunsPerSuccess + in.DecryptorRunDelta
	if out.RunsPerCopy <= 0 {
		return InventionEstimate{}, fmt.Errorf("decryptor leaves no runs")
	}
	out.CopiesNeeded = in.RequiredRuns / out.RunsPerCopy
	if in.RequiredRuns%out.RunsPerCopy != 0 {
		out.CopiesNeeded++
	}
	out.Probability = math.Min(1, in.BaseProbability*in.DecryptorProbability*in.ProbabilityMultiplier)
	if !validFactor(out.Probability) {
		return InventionEstimate{}, fmt.Errorf("invalid invention probability")
	}
	out.ExpectedAttempts = float64(out.CopiesNeeded) / out.Probability
	// float64(MaxInt64) rounds to 2^63, so equality is already unsafe.
	if math.IsInf(out.ExpectedAttempts, 0) || out.ExpectedAttempts >= float64(math.MaxInt64) {
		return InventionEstimate{}, fmt.Errorf("invention attempts overflow")
	}
	out.SuggestedAttempts = int64(math.Ceil(out.ExpectedAttempts))
	out.ExpectedSuccesses = float64(out.SuggestedAttempts) * out.Probability
	if in.DecryptorMEDelta > math.MaxInt64-2 || in.DecryptorTEDelta > math.MaxInt64-4 {
		return InventionEstimate{}, fmt.Errorf("invention efficiency overflow")
	}
	out.MaterialEfficiency = 2 + in.DecryptorMEDelta
	out.TimeEfficiency = 4 + in.DecryptorTEDelta
	return out, nil
}
