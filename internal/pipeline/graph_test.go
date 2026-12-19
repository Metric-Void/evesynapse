package pipeline

import (
	"math"
	"reflect"
	"testing"
)

func TestGrossAggregatesSharedDemandBeforeRounding(t *testing.T) {
	got, err := Gross([]Ingredient{{1, 1}, {2, 1}, {3, 1}}, []Recipe{
		{ProductID: 1, Output: 1, Inputs: []Ingredient{{3, 1}}},
		{ProductID: 2, Output: 1, Inputs: []Ingredient{{3, 1}}},
		{ProductID: 3, Output: 2, Inputs: []Ingredient{{4, 5}}},
	})
	if err != nil {
		t.Fatal(err)
	}
	want := []Requirement{{1, 1, 0, 1, 1}, {2, 1, 0, 1, 1}, {3, 1, 2, 2, 4}, {4, 0, 10, 0, 0}}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("got %#v; want %#v", got, want)
	}
}

func TestGrossRejectsInvalidGraphsAndOverflow(t *testing.T) {
	tests := []struct {
		name    string
		targets []Ingredient
		recipes []Recipe
	}{
		{"cycle", []Ingredient{{1, 1}}, []Recipe{{1, 1, []Ingredient{{2, 1}}}, {2, 1, []Ingredient{{1, 1}}}}},
		{"duplicate", nil, []Recipe{{ProductID: 1, Output: 1}, {ProductID: 1, Output: 1}}},
		{"bad target", []Ingredient{{1, 0}}, nil},
		{"bad input", nil, []Recipe{{1, 1, []Ingredient{{2, 0}}}}},
		{"target overflow", []Ingredient{{1, math.MaxInt64}, {1, 1}}, nil},
		{"output overflow", []Ingredient{{1, math.MaxInt64}}, []Recipe{{ProductID: 1, Output: 2}}},
		{"input overflow", []Ingredient{{1, math.MaxInt64}}, []Recipe{{1, 1, []Ingredient{{2, 2}}}}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if _, err := Gross(tt.targets, tt.recipes); err == nil {
				t.Fatal("expected error")
			}
		})
	}
}
