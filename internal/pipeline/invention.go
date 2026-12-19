package pipeline

import (
	"fmt"
	"math"

	"evesynapse/internal/industryrules"
)

// InventionPlan is an estimate, not a promise of the resulting copies.
// Materials include one decryptor per attempt when a decryptor is selected.
type InventionPlan struct {
	Estimate  industryrules.InventionEstimate
	Materials []Ingredient
}

// PlanInvention requires an explicitly chosen origin and skill multiplier.
// The stored SDE probability is the base probability before those factors.
func PlanInvention(origin InventionOrigin, decryptor *Decryptor, requiredRuns int64, skillMultiplier float64, materials []Ingredient) (InventionPlan, error) {
	if origin.BlueprintID <= 0 || origin.ProductBlueprintID <= 0 {
		return InventionPlan{}, fmt.Errorf("invalid invention origin")
	}
	input := industryrules.InventionInput{
		RequiredRuns: requiredRuns, RunsPerSuccess: origin.Runs,
		BaseProbability: origin.Probability, DecryptorProbability: 1, ProbabilityMultiplier: skillMultiplier,
	}
	if decryptor != nil {
		if decryptor.TypeID <= 0 {
			return InventionPlan{}, fmt.Errorf("invalid decryptor")
		}
		input.DecryptorProbability = decryptor.Probability
		input.DecryptorRunDelta = decryptor.RunsDelta
		input.DecryptorMEDelta = decryptor.MaterialDelta
		input.DecryptorTEDelta = decryptor.TimeDelta
	}
	estimate, err := industryrules.EstimateInvention(input)
	if err != nil {
		return InventionPlan{}, err
	}
	out := InventionPlan{Estimate: estimate}
	seen := map[int64]bool{}
	for _, material := range materials {
		if material.TypeID <= 0 || material.Quantity <= 0 || seen[material.TypeID] ||
			material.Quantity > math.MaxInt64/estimate.SuggestedAttempts ||
			(decryptor != nil && material.TypeID == decryptor.TypeID) {
			return InventionPlan{}, fmt.Errorf("invalid invention material")
		}
		seen[material.TypeID] = true
		out.Materials = append(out.Materials, Ingredient{TypeID: material.TypeID, Quantity: material.Quantity * estimate.SuggestedAttempts})
	}
	if decryptor != nil {
		out.Materials = append(out.Materials, Ingredient{TypeID: decryptor.TypeID, Quantity: estimate.SuggestedAttempts})
	}
	return out, nil
}
