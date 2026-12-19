package pipeline

import (
	"math"
	"testing"
)

func TestMaterialForLineRoundsPerLine(t *testing.T) {
	one, err := MaterialForLine(5, 1, 9, 10)
	if err != nil || one != 5 {
		t.Fatalf("one run %d: %v", one, err)
	}
	two, err := MaterialForLine(5, 2, 9, 10)
	if err != nil || two != 9 || 2*one != 10 {
		t.Fatalf("two runs %d: %v", two, err)
	}
	hull, err := MaterialForLine(1, 50, 1, 10)
	if err != nil || hull != 50 {
		t.Fatalf("one-per-run input %d: %v", hull, err)
	}
	if _, err := MaterialForLine(math.MaxInt64, 2, 1, 1); err == nil {
		t.Fatal("overflow accepted")
	}
}
