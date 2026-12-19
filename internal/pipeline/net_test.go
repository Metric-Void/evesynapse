package pipeline

import (
	"math"
	"reflect"
	"testing"
)

func TestNetStockOfParentReducesChildDemand(t *testing.T) {
	recipes := []Recipe{
		{ProductID: 1, Output: 1, Inputs: []Ingredient{{2, 2}}},
		{ProductID: 2, Output: 2, Inputs: []Ingredient{{3, 10}}},
	}
	rows, reservations, left, err := Net([]Ingredient{{1, 2}}, recipes,
		[]Lot{{2, 20, Hangar, 2}, {3, 10, Production, 3}}, 10, false)
	if err != nil {
		t.Fatal(err)
	}
	want := []NetRequirement{
		{TypeID: 1, Final: 2, Remaining: 2, Runs: 2, Produced: 2},
		{TypeID: 2, Intermediate: 4, Stock: 2, Remaining: 2, Runs: 1, Produced: 2},
		{TypeID: 3, Intermediate: 10, InProduction: 3, Remaining: 7},
	}
	if !reflect.DeepEqual(rows, want) {
		t.Fatalf("got %+v want %+v", rows, want)
	}
	if len(reservations) != 2 || !reservations[0].NeedsShipping || reservations[1].NeedsShipping ||
		left[0].Quantity != 0 || left[1].Quantity != 0 {
		t.Fatalf("reservations %+v remaining %+v", reservations, left)
	}
}

func TestNetDoesNotExpandCoveredOverflowingGrossDemand(t *testing.T) {
	rows, _, _, err := Net([]Ingredient{{1, math.MaxInt64}},
		[]Recipe{{1, 1, []Ingredient{{2, 2}}}},
		[]Lot{{1, 10, Hangar, math.MaxInt64}}, 10, false)
	if err != nil || len(rows) != 1 || rows[0].Remaining != 0 {
		t.Fatalf("fully covered requirement: %+v %v", rows, err)
	}
}

func TestNetAggregatesSharedIntermediateAndSeparatesFinal(t *testing.T) {
	recipes := []Recipe{
		{1, 1, []Ingredient{{3, 1}}},
		{2, 1, []Ingredient{{3, 1}}},
		{3, 2, []Ingredient{{4, 5}}},
	}
	rows, _, _, err := Net([]Ingredient{{1, 1}, {2, 1}, {3, 1}}, recipes,
		[]Lot{{3, 10, Hangar, 1}, {3, 10, Production, 1}}, 10, true)
	if err != nil {
		t.Fatal(err)
	}
	// Build-new preserves the final target even with physical final stock;
	// that stock can still satisfy one unit of intermediate demand.
	if rows[2] != (NetRequirement{TypeID: 3, Final: 1, Intermediate: 2, Stock: 1, InProduction: 1, Remaining: 1, Runs: 1, Produced: 2}) ||
		rows[3].Intermediate != 5 {
		t.Fatalf("net requirements %+v", rows)
	}
}

func TestNetQueueCarriesOnlyUnreservedLots(t *testing.T) {
	lots := []Lot{{1, 10, Hangar, 250}, {1, 10, Production, 100}}
	_, _, left, err := Net([]Ingredient{{1, 200}}, nil, lots, 10, false)
	if err != nil {
		t.Fatal(err)
	}
	rows, _, left, err := Net([]Ingredient{{1, 200}}, nil, left, 10, false)
	if err != nil || rows[0].Stock != 50 || rows[0].InProduction != 100 || rows[0].Remaining != 50 ||
		left[0].Quantity != 0 || left[1].Quantity != 0 || lots[0].Quantity != 250 {
		t.Fatalf("queue result %+v left %+v err %v", rows, left, err)
	}
}
