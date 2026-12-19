package pipeline

import (
	"math"
	"testing"
)

func TestValueReactionUsesBuyAndReprocessingFee(t *testing.T) {
	result, err := ValueReaction([]Ingredient{{1, 4}}, []Ingredient{{2, 3}, {3, 2}},
		map[int64]float64{1: 10, 2: 20, 3: 5}, map[int64]float64{2: 8, 3: 4}, .1)
	if err != nil || result.InputCost != 40 || result.OutputValue != 70 ||
		math.Abs(result.ReprocessFee-3.2) > 1e-9 || math.Abs(result.ProfitRatio-.67) > 1e-9 {
		t.Fatalf("comparison %+v: %v", result, err)
	}
	if _, err := ValueReaction([]Ingredient{{1, 4}}, []Ingredient{{2, 3}}, map[int64]float64{1: 10}, nil, 0); err == nil {
		t.Fatal("missing output price accepted")
	}
	if _, err := ValueReaction([]Ingredient{{1, 4}}, []Ingredient{{2, 3}}, map[int64]float64{1: 10, 2: 20}, nil, .1); err == nil {
		t.Fatal("missing fee price accepted")
	}
}
