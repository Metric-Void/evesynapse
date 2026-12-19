package pipeline

import "testing"

func TestPlanInventionDecryptor(t *testing.T) {
	origin := InventionOrigin{BlueprintID: 691, ProductBlueprintID: 11401, Runs: 1, Probability: .3}
	decryptor := Decryptor{TypeID: 34201, Probability: 1.2, MaterialDelta: 2, TimeDelta: 10, RunsDelta: 1}
	got, err := PlanInvention(origin, &decryptor, 4, 1, []Ingredient{{TypeID: 100, Quantity: 2}})
	if err != nil || got.Estimate.RunsPerCopy != 2 || got.Estimate.CopiesNeeded != 2 ||
		got.Estimate.SuggestedAttempts != 6 || got.Estimate.MaterialEfficiency != 4 ||
		len(got.Materials) != 2 || got.Materials[0].Quantity != 12 || got.Materials[1].Quantity != 6 {
		t.Fatalf("decryptor estimate %+v: %v", got, err)
	}
	plain, err := PlanInvention(origin, nil, 4, 1, []Ingredient{{TypeID: 100, Quantity: 2}})
	if err != nil || plain.Estimate.SuggestedAttempts != 14 || plain.Estimate.MaterialEfficiency != 2 {
		t.Fatalf("plain estimate %+v: %v", plain, err)
	}
}
