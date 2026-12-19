package pipeline

import (
	"reflect"
	"testing"
)

func TestConvertRoundsAfterAllCompletePortions(t *testing.T) {
	out, remainder, err := Convert(Conversion{
		InputType: 1, PortionSize: 100,
		Outputs: []Ingredient{{2, 3}, {3, 1}},
	}, 250, 1, 2)
	if err != nil || remainder != 50 || !reflect.DeepEqual(out, []Ingredient{{2, 3}, {3, 1}}) {
		t.Fatalf("outputs %v remainder %d error %v", out, remainder, err)
	}
}

func TestConvertRejectsInvalidAndOverflow(t *testing.T) {
	c := Conversion{InputType: 1, PortionSize: 1, Outputs: []Ingredient{{2, 2}}}
	if _, _, err := Convert(c, 1, 2, 1); err == nil {
		t.Fatal("yield above one accepted")
	}
	if _, _, err := Convert(c, int64(^uint64(0)>>1), 1, 1); err == nil {
		t.Fatal("overflow accepted")
	}
}
